package schedules

import (
	"context"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	schedulesdata "github.com/dearsprout/sprout/internal/features/schedules/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/tool"
	permissions "github.com/dearsprout/sprout/internal/security/review/permission"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	"time"
)

func (s *SchedulesStore) SetScheduledReadPlan(plan func(context.Context, workdata.Work, int, tool.Call) (permissions.Action, bool, error)) {
	s.ContextMu.Lock()
	defer s.ContextMu.Unlock()
	s.ScheduledReadPlan = plan
}

func (s *SchedulesStore) CheckScheduledReads(ctx context.Context, work workdata.Work) error {
	ctx, err := transaction.FreshScheduledReads(ctx, s.DB, work)
	if err != nil {
		return err
	}
	_, current, err := transaction.ScheduledReadSignature(ctx, s.Pool, work.SessionID, work.ID, "")
	if err == nil && !current {
		return recorderr.ErrConflict
	}
	return err
}

func queueScheduledFollowup(ctx context.Context, tx *common.Tx, task schedulesdata.Task, runID, trigger string, due, now time.Time) error {
	if trigger == "scheduled" && task.MaxRuns == 0 && (task.Interval > 0 || task.Cron != "") {
		var outstanding bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (
			SELECT 1 FROM job_runs WHERE job_id=?1 AND status IN ('queued','running')
			UNION ALL SELECT 1 FROM deliveries WHERE job_id=?1 AND status='pending'
		)`, task.ID).Scan(&outstanding); err != nil || outstanding {
			return err
		}
	}
	if trigger == "manual" && task.MaxRuns > 0 {
		var active bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM job_runs
			WHERE job_id=?1 AND status IN ('queued','running'))`, task.ID).Scan(&active); err != nil {
			return err
		}
		if active {
			return recorderr.ErrConflict
		}
	}
	slot, err := availableTaskRunSlot(ctx, tx, task, trigger, due)
	if err != nil {
		return err
	}
	due = time.UnixMilli(slot)
	tag, err := tx.ExecContext(ctx, `INSERT INTO job_runs
		(job_run_id,job_id,scheduled_at,trigger_kind,status)
		VALUES(?1,?2,?3,?4,'queued') ON CONFLICT(job_run_id) DO NOTHING`, runID, task.ID, common.TimeBind(due), trigger)
	if err != nil || common.Affected(tag) == 0 {
		return err
	}
	var work workdata.Work
	if err := transaction.Submit(ctx, tx, workdata.Submission{
		ID: recorderr.NewID(), SessionID: task.SessionID, Kind: workdata.KindResearch, Text: task.Text, Scheduled: true,
		ScheduledPublicResearch: task.PublicResearch,
	}, &work); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "UPDATE job_runs SET request_id=?2 WHERE job_run_id=?1", runID, work.ID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE jobs SET last_status='queued',last_run_at=?2 WHERE job_id=?1`, task.ID, common.TimeBind(now)); err != nil {
		return err
	}
	if trigger == "manual" {
		return transaction.AppendCurrentTaskUpdate(ctx, tx, task.ID)
	}
	return nil
}

// A manual run or a reschedule can collide with a recorded run's millisecond.
// The stable run ID still uses the originally planned occurrence.
func availableTaskRunSlot(ctx context.Context, tx *common.Tx, task schedulesdata.Task, trigger string, due time.Time) (int64, error) {
	rows, err := tx.QueryContext(ctx, `SELECT scheduled_at FROM job_runs
 WHERE job_id=?1 AND substr(scheduled_at,1,23)>=substr(?2,1,23)
 ORDER BY substr(scheduled_at,1,23)`, task.ID, common.TimeBind(due))
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	slot := due.UnixMilli()
	for {
		if trigger == "manual" && slot == task.Due.UnixMilli() {
			slot++
		}
		if !rows.Next() {
			return slot, rows.Err()
		}
		var existing time.Time
		if err := rows.Scan(common.TimeInto(&existing)); err != nil {
			return 0, err
		}
		if existing.UnixMilli() > slot {
			return slot, nil
		}
		if existing.UnixMilli() == slot {
			slot++
		}
	}
}

func cancelScheduledWork(ctx context.Context, tx *common.Tx, jobID string) error {
	rows, err := tx.QueryContext(ctx, `SELECT request_id FROM job_runs
		WHERE job_id=?1 AND status IN ('queued','running') AND request_id IS NOT NULL`, jobID)
	if err != nil {
		return err
	}
	ids, err := common.CollectRows(rows, common.ScanScalar[string])
	if err != nil {
		return err
	}
	for _, id := range ids {
		if err := transaction.CancelWork(ctx, tx, id); err != nil {
			return err
		}
	}
	return nil
}
