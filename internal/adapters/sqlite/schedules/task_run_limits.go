package schedules

import (
	"context"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	schedulesdata "github.com/dearsprout/sprout/internal/features/schedules/contract"
	"github.com/dearsprout/sprout/internal/runtime/job"
	"strconv"
	"time"
)

func scheduledTaskRunID(task schedulesdata.Task) string {
	return "schedule:" + task.ID + ":" + strconv.FormatInt(task.Due.UnixMilli(), 10)
}

// A finite plan advances from the recorded due slot. An overdue slot is marked
// skipped once the next slot is due, so a restart cannot produce a burst of runs.
func tickLimitedTask(ctx context.Context, tx *common.Tx, task schedulesdata.Task, now time.Time) error {
	if task.ScheduledRuns >= task.MaxRuns {
		return closeLimitedTask(ctx, tx, task.ID)
	}
	next := task.Due.Add(time.Duration(task.Interval) * time.Second)
	if task.Cron != "" {
		var err error
		next, err = job.NextCron(task.Cron, task.TimeZone, task.Due)
		if err != nil {
			return err
		}
	}
	id := scheduledTaskRunID(task)
	var skip string
	if !next.After(now) {
		skip = "schedule_missed"
	} else if task.Mode == schedulesdata.TaskFollowup {
		var active bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(
			SELECT 1 FROM job_runs WHERE job_id=?1 AND status IN ('queued','running'))`, task.ID).Scan(&active); err != nil {
			return err
		}
		if active {
			skip = "previous_run_active"
		}
	}
	if skip != "" {
		if err := skipLimitedTaskSlot(ctx, tx, task, id, skip, now); err != nil {
			return err
		}
	} else if err := recordRun(ctx, tx, task, id, "scheduled", task.Due, now); err != nil {
		return err
	}
	var used int64
	if err := tx.QueryRowContext(ctx, transaction.ScheduledRunCount+"?1", task.ID).Scan(&used); err != nil {
		return err
	}
	if used >= task.MaxRuns {
		next = task.Due // The last scheduled slot remains visible after completion.
	}
	if _, err := tx.ExecContext(ctx, `UPDATE jobs AS j SET next_run_at=?2,last_run_at=?3,
		last_status=r.status,
		last_success_at=CASE WHEN r.status='succeeded' THEN ?3 ELSE j.last_success_at END,
		updated_at=utc_now()
		FROM job_runs r WHERE j.job_id=?1 AND r.job_run_id=?4 AND r.job_id=j.job_id`,
		task.ID, common.TimeBind(next), common.TimeBind(now), id); err != nil {
		return err
	}
	if used >= task.MaxRuns {
		return closeLimitedTask(ctx, tx, task.ID)
	}
	return transaction.AppendCurrentTaskUpdate(ctx, tx, task.ID)
}

func closeLimitedTask(ctx context.Context, tx *common.Tx, id string) error {
	if _, err := tx.ExecContext(ctx, `UPDATE jobs SET is_enabled=false,updated_at=utc_now() WHERE job_id=?1`, id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE job_inputs SET status='done' WHERE job_id=?1`, id); err != nil {
		return err
	}
	return transaction.AppendCurrentTaskUpdate(ctx, tx, id)
}

func skipLimitedTaskSlot(ctx context.Context, tx *common.Tx, task schedulesdata.Task, id, reason string, now time.Time) error {
	slot, err := availableTaskRunSlot(ctx, tx, task, "scheduled", task.Due)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO job_runs
		(job_run_id,job_id,scheduled_at,trigger_kind,finished_at,status,error_text)
		VALUES(?1,?2,?3,'scheduled',?4,'skipped',?5) ON CONFLICT(job_run_id) DO NOTHING`,
		id, task.ID, common.TimeBind(time.UnixMilli(slot)), common.TimeBind(now), reason)
	return err
}
