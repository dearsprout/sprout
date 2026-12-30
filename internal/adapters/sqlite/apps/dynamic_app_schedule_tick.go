package apps

import (
	"context"
	"database/sql"
	"errors"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	dynamicdata "github.com/dearsprout/sprout/internal/features/apps/dynamic/contract"
	"github.com/dearsprout/sprout/internal/runtime/job"
	"github.com/dearsprout/sprout/internal/shared/quota"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	"strings"
	"time"
)

const (
	dynamicScheduleCallPrefix = "app_schedule_"
	dynamicScheduleAttempts   = 3
)

var errDynamicScheduleDeleted = errors.New("schedule deleted")

type DynamicScheduleClaim struct {
	Schedule     dynamicdata.Schedule
	ScheduledFor time.Time
	CallID       string
	Attempt      int
}

type DynamicScheduleClaimKey struct{}

func validateDynamicAppScheduleCall(ctx context.Context, appID, version, actionCallID string) error {
	claim, scheduled := ctx.Value(DynamicScheduleClaimKey{}).(DynamicScheduleClaim)
	if scheduled {
		if claim.Schedule.AppID != appID || claim.Schedule.Version != version || claim.CallID != actionCallID {
			return recorderr.ErrInvalid
		}
	} else if strings.HasPrefix(actionCallID, dynamicScheduleCallPrefix) {
		return recorderr.ErrInvalid
	}
	return nil
}

// guardDynamicAppSchedule runs in the transaction that applies the action.
// A reclaimed lease or explicit deletion invalidates a previous attempt before it can write.
func guardDynamicAppSchedule(ctx context.Context, tx *common.Tx, appID, version, actionCallID string) error {
	if err := validateDynamicAppScheduleCall(ctx, appID, version, actionCallID); err != nil {
		return err
	}
	claim, scheduled := ctx.Value(DynamicScheduleClaimKey{}).(DynamicScheduleClaim)
	if !scheduled {
		return nil
	}
	var status string
	err := tx.QueryRowContext(ctx, `SELECT ds.status
		FROM active_app_schedule_runs r JOIN active_app_schedules ds USING(app_id,schedule_id)
		WHERE r.app_id=?1 AND r.schedule_id=?2 AND r.scheduled_at=?3 AND r.action_id=?4
			AND r.attempt_count=?5 AND r.status='running' AND r.lease_expires_at>utc_now() AND ds.publication_id=?6`,
		appID, claim.Schedule.ID, common.TimeBind(claim.ScheduledFor), actionCallID, claim.Attempt, version).Scan(&status)
	if errors.Is(err, sql.ErrNoRows) {
		return job.ErrLease
	}
	if err != nil {
		return err
	}
	switch status {
	case dynamicdata.ScheduleActive, dynamicdata.SchedulePaused:
		return nil
	case dynamicdata.ScheduleDeleted:
		return errDynamicScheduleDeleted
	case dynamicdata.ScheduleStale:
		return dynamicdata.ErrPublicationChanged
	default:
		return job.ErrLease
	}
}

func (s *AppsStore) ClaimDynamicAppSchedule(ctx context.Context, now time.Time) (DynamicScheduleClaim, error) {
	return s.ClaimDynamicSchedule(ctx, now, false)
}

func (s *AppsStore) ClaimDynamicSchedule(ctx context.Context, now time.Time, capabilities bool) (DynamicScheduleClaim, error) {
	var claim DynamicScheduleClaim
	leaseSeconds := 15
	if capabilities {
		leaseSeconds = 200
	}
	const allowed = ` AND NOT EXISTS (SELECT 1 FROM json_each(pub.definition_json,'$.capabilities') c,json_each(c.value,'$.uses') u WHERE c.value->>'action'=ds.action_name AND ((u.value='inference' AND NOT :textOK) OR (u.value='image' AND NOT :imageOK)))`
	textOK, imageOK := sql.Named("textOK", quota.Available(ctx, "app_builder")), sql.Named("imageOK", quota.Available(ctx, "@image"))
	err := s.Write(ctx, func(tx *common.Tx) error {
		err := tx.QueryRowContext(ctx, `SELECT r.app_id,r.schedule_id,r.scheduled_at,r.action_id,
			ds.publication_id,ds.action_name,ds.args_json,ds.status,ds.max_runs,`+dynamicScheduleRunCount+`
			FROM active_app_schedule_runs r JOIN active_app_schedules ds USING(app_id,schedule_id)
			JOIN active_app_publications pub ON pub.app_id=ds.app_id AND pub.publication_id=ds.publication_id
			WHERE r.status='running' AND r.lease_expires_at<=utc_now()
			AND (`+transaction.ScheduleUsesCapabilities+`)=?1`+allowed+`
			ORDER BY r.lease_expires_at,r.action_id LIMIT 1`, capabilities, textOK, imageOK).Scan(
			&claim.Schedule.AppID, &claim.Schedule.ID, common.TimeInto(&claim.ScheduledFor), &claim.CallID,
			&claim.Schedule.Version, &claim.Schedule.Action, common.JsonInto(&claim.Schedule.Args), &claim.Schedule.Status,
			&claim.Schedule.MaxRuns, &claim.Schedule.ScheduledRuns,
		)
		if err == nil {
			return tx.QueryRowContext(ctx, `UPDATE app_schedule_runs
				SET attempt_count=attempt_count+(lease_expires_at<>'1970-01-01 00:00:00.000000000+00:00'),lease_expires_at=(strftime('%Y-%m-%d %H:%M:%f', 'now', (+?2) || ' seconds') || '000000+00:00')
				WHERE action_id=?1 RETURNING attempt_count`, claim.CallID, leaseSeconds).Scan(&claim.Attempt)
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		const due = `SELECT ` + dynamicScheduleColumns + `
			FROM active_app_schedules ds
			JOIN active_apps d ON d.app_id=ds.app_id AND d.publication_id=ds.publication_id
			JOIN active_app_publications pub ON pub.app_id=ds.app_id AND pub.publication_id=ds.publication_id
			JOIN active_session_settings p ON p.session_id=ds.app_id AND p.kind='app'
			JOIN active_sessions s ON s.session_id=ds.app_id AND s.archived_at IS NULL
			WHERE ds.status='active' AND ds.next_run_at<=?1 AND (` + transaction.ScheduleUsesCapabilities + `)=?2` + allowed + `
			AND (ds.max_runs IS NULL OR ` + dynamicScheduleRunCount + ` < ds.max_runs) AND NOT EXISTS (
				SELECT 1 FROM active_app_schedule_runs r
				WHERE r.app_id=ds.app_id AND r.schedule_id=ds.schedule_id AND r.status='running')
			ORDER BY ds.next_run_at,ds.app_id,ds.schedule_id LIMIT 1`
		claim.Schedule, err = scanDynamicSchedule(tx.QueryRowContext(ctx, due, common.TimeBind(now), capabilities, textOK, imageOK))
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		claim.ScheduledFor = *claim.Schedule.NextRunAt
		claim.CallID = dynamicScheduleCallPrefix + recorderr.NewID()
		claim.Attempt = 1
		claim.Schedule.ScheduledRuns++
		var next *time.Time
		if claim.Schedule.Cron != "" && !claim.Schedule.LimitReached() {
			due, err := job.NextCron(claim.Schedule.Cron, claim.Schedule.TimeZone, now)
			if err != nil {
				return err
			}
			next = &due
		}
		_, err = tx.ExecContext(ctx, `UPDATE app_schedules SET next_run_at=?3
			WHERE app_id=?1 AND schedule_id=?2`, claim.Schedule.AppID, claim.Schedule.ID, common.TimeBind(next))
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO app_schedule_runs
			(app_id,schedule_id,scheduled_at,action_id,status,attempt_count,lease_expires_at,started_at)
			VALUES(?1,?2,?3,?4,'running',1,(strftime('%Y-%m-%d %H:%M:%f', 'now', (+?5) || ' seconds') || '000000+00:00'),utc_now())`,
			claim.Schedule.AppID, claim.Schedule.ID, common.TimeBind(claim.ScheduledFor), claim.CallID, leaseSeconds)
		return err
	})
	return claim, err
}

func (s *AppsStore) TickDynamicAppSchedules(ctx context.Context, now time.Time) error {
	claim, err := s.ClaimDynamicAppSchedule(ctx, now)
	if err != nil || claim.CallID == "" {
		return err
	}
	return s.RunDynamicAppSchedule(ctx, claim)
}

func (s *AppsStore) RunDynamicAppSchedule(ctx context.Context, claim DynamicScheduleClaim) error {
	schedule := claim.Schedule
	call, err := storedDynamicCall(schedule.Action, claim.CallID, schedule.Args)
	if err != nil {
		return s.finishDynamicAppSchedule(ctx, claim, nil, "app_operation_failed")
	}
	fingerprint, err := s.actionFingerprint(ctx, schedule.AppID, schedule.Version, call)
	if err != nil {
		return s.finishDynamicAppSchedule(ctx, claim, nil, "app_operation_failed")
	}
	// A committed receipt can settle a run whose first worker exited before recording
	// success, even after the app was archived or the schedule retired.
	reply, found, err := dynamicReceipt(ctx, s.Pool, schedule.AppID, call.ID, fingerprint[:])
	if err != nil {
		return err
	}
	if !found {
		switch schedule.Status {
		case dynamicdata.ScheduleDeleted:
			err = errDynamicScheduleDeleted
		case dynamicdata.ScheduleStale:
			err = dynamicdata.ErrPublicationChanged
		default:
			runCtx := context.WithValue(ctx, DynamicScheduleClaimKey{}, claim)
			reply, _, err = s.ActOnDynamicApp(runCtx, schedule.AppID, schedule.Version, call)
		}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	switch {
	case errors.Is(err, quota.ErrPaused):
		return s.Write(ctx, func(tx *common.Tx) error {
			_, err := tx.ExecContext(ctx, `UPDATE app_schedule_runs SET lease_expires_at='1970-01-01 00:00:00.000000000+00:00' WHERE action_id=? AND attempt_count=? AND status='running'`, claim.CallID, claim.Attempt)
			return err
		})
	case errors.Is(err, dynamicdata.ErrSourceFailed), errors.Is(err, context.DeadlineExceeded):
		return s.finishDynamicAppSchedule(ctx, claim, nil, dynamicdata.ErrSourceFailed.Error())
	case err == nil:
		return s.finishDynamicAppSchedule(ctx, claim, &reply.Revision, "")
	case errors.Is(err, job.ErrLease):
		return nil
	case errors.Is(err, dynamicdata.ErrStateChanged), errors.Is(err, dynamicdata.ErrRuntimeBusy):
		if claim.Attempt < dynamicScheduleAttempts {
			return s.deferDynamicAppSchedule(ctx, claim)
		}
	case !errors.Is(err, dynamicdata.ErrOperationFailed) && !errors.Is(err, dynamicdata.ErrOperationMissing) &&
		!errors.Is(err, dynamicdata.ErrPublicationChanged) && !errors.Is(err, recorderr.ErrNotFound) &&
		!errors.Is(err, errDynamicScheduleDeleted) && !errors.Is(err, dynamicdata.ErrTaskForbidden) &&
		!errors.Is(err, dynamicdata.ErrCapabilityForbidden) && !errors.Is(err, dynamicdata.ErrPublicSearchDenied):
		return err
	}
	return s.finishDynamicAppSchedule(ctx, claim, nil, dynamicScheduleErrorCode(err))
}

func dynamicScheduleErrorCode(err error) string {
	switch {
	case errors.Is(err, dynamicdata.ErrPublicationChanged):
		return "publication_changed"
	case errors.Is(err, dynamicdata.ErrOperationMissing):
		return "app_operation_not_found"
	case errors.Is(err, recorderr.ErrNotFound):
		return "app_unavailable"
	case errors.Is(err, errDynamicScheduleDeleted):
		return "schedule_deleted"
	case errors.Is(err, dynamicdata.ErrStateChanged):
		return "app_state_changed"
	case errors.Is(err, dynamicdata.ErrRuntimeBusy):
		return "app_runtime_busy"
	case errors.Is(err, dynamicdata.ErrTaskForbidden):
		return "app_task_forbidden"
	case errors.Is(err, dynamicdata.ErrCapabilityForbidden):
		return dynamicdata.ErrCapabilityForbidden.Error()
	case errors.Is(err, dynamicdata.ErrPublicSearchDenied):
		return dynamicdata.ErrPublicSearchDenied.Error()
	default:
		return "app_operation_failed"
	}
}

func (s *AppsStore) deferDynamicAppSchedule(ctx context.Context, claim DynamicScheduleClaim) error {
	return s.Write(ctx, func(tx *common.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE app_schedule_runs SET lease_expires_at=(strftime('%Y-%m-%d %H:%M:%f', 'now', '+1 second') || '000000+00:00')
			WHERE action_id=?1 AND attempt_count=?2 AND status='running'`, claim.CallID, claim.Attempt)
		return err
	})
}

func (s *AppsStore) finishDynamicAppSchedule(ctx context.Context, claim DynamicScheduleClaim, revision *int64, code string) error {
	return s.Write(ctx, func(tx *common.Tx) error {
		status := "succeeded"
		if code != "" {
			status = "failed"
		}
		tag, err := tx.ExecContext(ctx, `UPDATE app_schedule_runs
			SET status=?3,finished_at=utc_now(),lease_expires_at=NULL,revision=?4,error_code=?5
			WHERE action_id=?1 AND attempt_count=?2 AND status='running'`, claim.CallID, claim.Attempt, status, revision, code)
		if err != nil || common.Affected(tag) == 0 {
			return err
		}
		if status == "failed" {
			// A terminal schedule run cannot be retried by a page.
			if _, err = tx.ExecContext(ctx, `DELETE FROM app_actions WHERE app_id=? AND action_id=?`, claim.Schedule.AppID, claim.CallID); err != nil {
				return err
			}
		}
		_, err = tx.ExecContext(ctx, `UPDATE app_schedules AS ds SET status='completed',next_run_at=NULL
			WHERE ds.app_id=?1 AND ds.schedule_id=?2 AND ds.status IN ('active','paused')
			AND (ds.run_at IS NOT NULL OR ds.max_runs <= `+dynamicScheduleRunCount+`)`,
			claim.Schedule.AppID, claim.Schedule.ID)
		return err
	})
}
