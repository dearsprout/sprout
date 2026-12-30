package apps

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	dynamicdata "github.com/dearsprout/sprout/internal/features/apps/dynamic/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/job"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	"slices"
	"strings"
	"time"
)

const dynamicScheduleRunCount = `(SELECT count(*) FROM active_app_schedule_runs counted
	WHERE counted.app_id=ds.app_id AND counted.schedule_id=ds.schedule_id)`

const dynamicScheduleColumns = `ds.app_id,ds.schedule_id,ds.publication_id,ds.action_name,ds.args_json,ds.run_at,ds.cron,
	ds.time_zone,ds.next_run_at,ds.status,ds.max_runs,` + dynamicScheduleRunCount

const dynamicScheduleReturning = `app_id,schedule_id,publication_id,action_name,args_json,run_at,cron,time_zone,next_run_at,status,max_runs,(SELECT count(*) FROM active_app_schedule_runs counted WHERE counted.app_id=app_schedules.app_id AND counted.schedule_id=app_schedules.schedule_id)`

func scanDynamicSchedule(row common.Scanner) (dynamicdata.Schedule, error) {
	var schedule dynamicdata.Schedule
	err := row.Scan(&schedule.AppID, &schedule.ID, &schedule.Version, &schedule.Action, common.JsonInto(&schedule.Args), common.NullableTimeInto(&schedule.RunAt), &schedule.Cron, &schedule.TimeZone, common.NullableTimeInto(&schedule.NextRunAt), &schedule.Status,
		&schedule.MaxRuns, &schedule.ScheduledRuns)
	return schedule, err
}

func dynamicScheduleTiming(input dynamicdata.ScheduleInput, now time.Time) (dynamicdata.ScheduleInput, time.Time, error) {
	call := dynamicdata.Call{Name: input.Action, Args: input.Args, ID: input.ID}
	if err := call.Normalize(true); err != nil || !dynamicdata.ValidVersion(input.Version) {
		return input, time.Time{}, recorderr.ErrInvalid
	}
	input.Args = call.Args
	input.Cron = strings.Join(strings.Fields(input.Cron), " ")
	if (input.RunAt == nil) == (input.Cron == "") {
		return input, time.Time{}, recorderr.ErrInvalid
	}
	if input.MaxRuns != nil && (*input.MaxRuns < 1 || input.RunAt != nil) {
		return input, time.Time{}, recorderr.ErrInvalid
	}
	if input.TimeZone == "" {
		input.TimeZone = "UTC"
	}
	if len(input.TimeZone) > 64 || strings.ContainsAny(input.TimeZone, " \t\r\n") || input.TimeZone == "Local" {
		return input, time.Time{}, recorderr.ErrInvalid
	}
	if _, err := time.LoadLocation(input.TimeZone); err != nil {
		return input, time.Time{}, recorderr.ErrInvalid
	}
	if input.RunAt != nil {
		due := input.RunAt.UTC().Truncate(time.Microsecond)
		if due.IsZero() || due.Year() < 1 || due.Year() > 9999 {
			return input, time.Time{}, recorderr.ErrInvalid
		}
		input.RunAt = &due
		return input, due, nil
	}
	next, err := job.NextCron(input.Cron, input.TimeZone, now)
	if err != nil {
		return input, time.Time{}, recorderr.ErrInvalid
	}
	return input, next, nil
}

func storedDynamicCall(name, callID string, storedArgs json.RawMessage) (dynamicdata.Call, error) {
	var args bytes.Buffer
	if err := json.Compact(&args, storedArgs); err != nil {
		return dynamicdata.Call{}, recorderr.ErrInvalid
	}
	call := dynamicdata.Call{ID: callID, Name: name, Args: args.Bytes()}
	if err := call.Normalize(callID != ""); err != nil {
		return dynamicdata.Call{}, err
	}
	return call, nil
}

func (s *AppsStore) DynamicAppSchedules(ctx context.Context, appID string) ([]dynamicdata.Schedule, error) {
	tx, err := s.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := requireDynamicScheduleApp(ctx, tx, appID); err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT `+dynamicScheduleColumns+` FROM active_app_schedules ds
		WHERE app_id=?1 AND status<>'deleted' ORDER BY next_run_at NULLS LAST,schedule_id`, appID)
	if err != nil {
		return nil, err
	}
	schedules, err := common.CollectRows(rows, func(row common.Scanner) (dynamicdata.Schedule, error) { return scanDynamicSchedule(row) })
	if err != nil {
		return nil, err
	}
	return schedules, tx.Commit()
}

func requireDynamicScheduleApp(ctx context.Context, tx *common.Tx, id string) error {
	var currentVersion string
	return transaction.Missing(tx.QueryRowContext(ctx, `SELECT d.publication_id`+openDynamicApp, id).Scan(&currentVersion))
}

func (s *AppsStore) CreateDynamicAppScheduleForWork(ctx context.Context, work workdata.Work, appID string, input dynamicdata.ScheduleInput) (dynamicdata.Schedule, bool, error) {
	if work.Kind != workdata.KindChat || work.Scheduled || input.ID == "" {
		return dynamicdata.Schedule{}, false, recorderr.ErrInvalid
	}
	var schedule dynamicdata.Schedule
	var created bool
	err := s.Write(ctx, func(tx *common.Tx) error {
		if err := requireDynamicAppForegroundWork(ctx, tx, work); err != nil {
			return err
		}
		var err error
		schedule, created, err = InsertDynamicSchedule(ctx, tx, appID, input)
		return err
	})
	return schedule, created && err == nil, err
}

func InsertDynamicSchedule(ctx context.Context, tx *common.Tx, appID string, input dynamicdata.ScheduleInput) (dynamicdata.Schedule, bool, error) {
	input, next, err := dynamicScheduleTiming(input, time.Now())
	if err != nil {
		return dynamicdata.Schedule{}, false, err
	}

	snapshot, err := DynamicSnapshot(ctx, tx, appID)
	if err != nil {
		return dynamicdata.Schedule{}, false, err
	}
	schedule, err := scanDynamicSchedule(tx.QueryRowContext(ctx, `SELECT `+dynamicScheduleColumns+` FROM active_app_schedules ds
			WHERE app_id=?1 AND schedule_id=?2`, appID, input.ID))
	if err == nil {
		var same bool
		if err := tx.QueryRowContext(ctx, `SELECT publication_id=?3 AND action_name=?4 AND args_json=?5
				AND run_at IS NOT DISTINCT FROM ?6 AND cron=?7 AND time_zone=?8 AND max_runs IS NOT DISTINCT FROM ?9
				FROM active_app_schedules WHERE app_id=?1 AND schedule_id=?2`,
			appID, input.ID, input.Version, input.Action, common.JsonBind(input.Args), common.TimeBind(input.RunAt), input.Cron, input.TimeZone, input.MaxRuns).Scan(&same); err != nil {
			return dynamicdata.Schedule{}, false, err
		}
		if !same || schedule.Status == dynamicdata.ScheduleDeleted {
			return dynamicdata.Schedule{}, false, recorderr.ErrConflict
		}
		return schedule, false, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return dynamicdata.Schedule{}, false, err
	}
	if snapshot.Version != input.Version {
		return dynamicdata.Schedule{}, false, dynamicdata.ErrPublicationChanged
	}
	if !slices.Contains(snapshot.Definition.Actions, input.Action) {
		return dynamicdata.Schedule{}, false, dynamicdata.ErrOperationMissing
	}
	if snapshot.Definition.IsTaskCallback(input.Action) {
		return dynamicdata.Schedule{}, false, dynamicdata.ErrTaskForbidden
	}
	schedule, err = scanDynamicSchedule(tx.QueryRowContext(ctx, `INSERT INTO app_schedules AS ds
			(app_id,schedule_id,publication_id,action_name,args_json,run_at,cron,time_zone,next_run_at,status,max_runs)
			VALUES(?1,?2,?3,?4,?5,?6,?7,?8,?9,'active',?10) RETURNING `+dynamicScheduleReturning,
		appID, input.ID, input.Version, input.Action, common.JsonBind(input.Args), common.TimeBind(input.RunAt), input.Cron, input.TimeZone, common.TimeBind(next), input.MaxRuns))
	if err != nil {
		return dynamicdata.Schedule{}, false, err
	}
	// JSONB can expand numeric spellings. Validate the representation that will be run.
	if _, err := storedDynamicCall(schedule.Action, input.ID, schedule.Args); err != nil {
		return dynamicdata.Schedule{}, false, err
	}
	return schedule, true, nil

}

func (s *AppsStore) SetDynamicAppSchedulePaused(ctx context.Context, appID, scheduleID string, paused bool) (dynamicdata.Schedule, error) {
	if !dynamicdata.ValidScheduleID(scheduleID) {
		return dynamicdata.Schedule{}, recorderr.ErrInvalid
	}
	var schedule dynamicdata.Schedule
	err := s.Write(ctx, func(tx *common.Tx) error {
		if err := requireDynamicScheduleApp(ctx, tx, appID); err != nil {
			return err
		}
		var err error
		schedule, err = scanDynamicSchedule(tx.QueryRowContext(ctx, `SELECT `+dynamicScheduleColumns+` FROM active_app_schedules ds
			WHERE app_id=?1 AND schedule_id=?2 AND status<>'deleted'`, appID, scheduleID))
		if err != nil {
			return transaction.Missing(err)
		}
		switch schedule.Status {
		case dynamicdata.ScheduleStale:
			return dynamicdata.ErrPublicationChanged
		case dynamicdata.ScheduleActive, dynamicdata.SchedulePaused:
		default:
			return recorderr.ErrConflict
		}
		status := dynamicdata.ScheduleActive
		if paused {
			status = dynamicdata.SchedulePaused
		}
		if status == schedule.Status {
			return nil
		}
		next := schedule.NextRunAt
		if schedule.LimitReached() {
			// The last occurrence can still finish while the schedule is paused or resumed.
			next = nil
		} else if !paused && schedule.Cron != "" {
			due, err := job.NextCron(schedule.Cron, schedule.TimeZone, time.Now())
			if err != nil {
				return err
			}
			next = &due
		}
		schedule, err = scanDynamicSchedule(tx.QueryRowContext(ctx, `UPDATE app_schedules AS ds SET status=?3,next_run_at=?4 WHERE app_id=?1 AND schedule_id=?2 RETURNING `+dynamicScheduleReturning,
			appID, scheduleID, status, common.TimeBind(next)))
		return err
	})
	return schedule, err
}

func (s *AppsStore) DeleteDynamicAppSchedule(ctx context.Context, appID, scheduleID string) error {
	if !dynamicdata.ValidScheduleID(scheduleID) {
		return recorderr.ErrInvalid
	}
	return s.Write(ctx, func(tx *common.Tx) error {
		if err := requireDynamicScheduleApp(ctx, tx, appID); err != nil {
			return err
		}
		tag, err := tx.ExecContext(ctx, `UPDATE app_schedules SET status='deleted',next_run_at=NULL
			WHERE app_id=?1 AND schedule_id=?2`, appID, scheduleID)
		if err != nil {
			return err
		}
		if common.Affected(tag) == 0 {
			return recorderr.ErrNotFound
		}
		return nil
	})
}

func (s *AppsStore) DynamicAppScheduleRuns(ctx context.Context, appID, scheduleID string, before *time.Time, limit int) ([]dynamicdata.ScheduleRun, error) {
	if !dynamicdata.ValidScheduleID(scheduleID) || limit < 1 || limit > 101 {
		return nil, recorderr.ErrInvalid
	}
	tx, err := s.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := requireDynamicScheduleApp(ctx, tx, appID); err != nil {
		return nil, err
	}
	var id string
	if err := tx.QueryRowContext(ctx, `SELECT schedule_id FROM active_app_schedules WHERE app_id=?1 AND schedule_id=?2`,
		appID, scheduleID).Scan(&id); err != nil {
		return nil, transaction.Missing(err)
	}
	rows, err := tx.QueryContext(ctx, `SELECT scheduled_at,started_at,finished_at,status,attempt_count,revision,error_code
		FROM active_app_schedule_runs WHERE app_id=?1 AND schedule_id=?2
			AND (?3 IS NULL OR scheduled_at<?3)
		ORDER BY scheduled_at DESC LIMIT ?4`, appID, scheduleID, common.TimeBind(before), limit)
	if err != nil {
		return nil, err
	}
	runs, err := common.CollectRows(rows, func(row common.Scanner) (dynamicdata.ScheduleRun, error) {
		var run dynamicdata.ScheduleRun
		err := row.Scan(common.TimeInto(&run.ScheduledFor), common.TimeInto(&run.StartedAt), common.NullableTimeInto(&run.FinishedAt), &run.Status, &run.Attempts, &run.Revision, &run.Error)
		return run, err
	})
	if err != nil {
		return nil, err
	}
	return runs, tx.Commit()
}
