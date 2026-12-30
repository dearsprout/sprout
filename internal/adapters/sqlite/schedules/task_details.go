package schedules

import (
	"context"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	schedulesdata "github.com/dearsprout/sprout/internal/features/schedules/contract"
	"github.com/dearsprout/sprout/internal/runtime/job"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	"time"
)

const taskInSession = ` WHERE j.job_id=?1 AND i.session_id=?2`

const taskInOpenSession = taskInSession + `
	AND EXISTS (SELECT 1 FROM active_sessions s WHERE s.session_id=i.session_id AND s.archived_at IS NULL)`

func (s *SchedulesStore) Task(ctx context.Context, sessionID, id string) (schedulesdata.Task, error) {
	task, err := transaction.ScanTask(s.Pool.QueryRowContext(ctx, transaction.TaskSelect+taskInSession, id, sessionID))
	return task, transaction.Missing(err)
}

func (s *SchedulesStore) TaskRuns(ctx context.Context, sessionID, id, before string, limit int) ([]schedulesdata.TaskRun, error) {
	if _, err := s.Task(ctx, sessionID, id); err != nil {
		return nil, err
	}
	var at *time.Time
	if before != "" {
		var bound time.Time
		if err := s.Pool.QueryRowContext(ctx, `SELECT scheduled_at FROM job_runs WHERE job_id=?1 AND job_run_id=?2`,
			id, before).Scan(common.TimeInto(&bound)); err != nil {
			return nil, transaction.Missing(err)
		}
		at = &bound
	}
	limit = min(max(limit, 1), schedulesdata.TaskRunPageSize)
	rows, err := s.Pool.QueryContext(ctx, `SELECT r.job_run_id,r.status,COALESCE(r.trigger_kind,''),
		r.scheduled_at,r.started_at,r.finished_at,COALESCE(w.work_id,''),
		COALESCE(o.status,CASE WHEN lim.max_runs IS NOT NULL AND i.kind='followup' AND r.status='succeeded'
			THEN 'quiet' ELSE '' END),
		CASE WHEN lim.max_runs IS NOT NULL AND r.status='skipped' THEN COALESCE(r.error_text,'') ELSE '' END,
		CASE WHEN r.status='failed' THEN COALESCE(r.error_text,'') ELSE '' END,COALESCE(o.last_error,'')
		FROM job_runs r JOIN active_job_inputs i USING(job_id)
		LEFT JOIN job_run_limits lim USING(job_id)
		LEFT JOIN deliveries o ON o.delivery_id=r.job_run_id
		LEFT JOIN active_work_items w ON w.work_id=r.request_id AND w.session_id=i.session_id
		WHERE r.job_id=?1 AND i.session_id=?2 AND (?3 IS NULL OR
			(r.scheduled_at,r.job_run_id)<(?3,?4))
		ORDER BY r.scheduled_at DESC,r.job_run_id DESC LIMIT ?5`, id, sessionID, common.TimeBind(at), before, limit+1)
	if err != nil {
		return nil, err
	}
	return common.CollectRows(rows, func(row common.Scanner) (schedulesdata.TaskRun, error) {
		var v schedulesdata.TaskRun
		err := row.Scan(&v.ID, &v.State, &v.Trigger, common.TimeInto(&v.ScheduledFor), common.NullableTimeInto(&v.StartedAt), common.NullableTimeInto(&v.FinishedAt), &v.WorkID, &v.DeliveryState, &v.SkipReason, &v.ExecutionReason, &v.DeliveryReason)
		return v, err
	})
}

func (s *SchedulesStore) SetTaskPaused(ctx context.Context, sessionID, id string, paused bool) (schedulesdata.Task, error) {
	var task schedulesdata.Task
	err := s.Write(ctx, func(tx *common.Tx) error {
		var err error
		task, err = transaction.ScanTask(tx.QueryRowContext(ctx, transaction.TaskSelect+taskInOpenSession, id, sessionID))
		if err != nil {
			return transaction.Missing(err)
		}
		if task.ArchivedAt != nil || (task.State != "scheduled" && task.State != "paused") {
			return recorderr.ErrConflict
		}
		nextState := "scheduled"
		if paused {
			nextState = "paused"
		}
		if task.State == nextState {
			return nil
		}
		due := task.Due
		now := time.Now().UTC()
		if !paused && !due.After(now) {
			switch {
			case task.Cron != "":
				due, err = job.NextCron(task.Cron, task.TimeZone, now)
				if err != nil {
					return err
				}
			case task.Interval > 0:
				interval := time.Duration(task.Interval) * time.Second
				due = due.Add((now.Sub(due)/interval + 1) * interval)
			}
		}
		if _, err := tx.ExecContext(ctx, "UPDATE job_inputs SET status=?2 WHERE job_id=?1", id, nextState); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE jobs SET is_enabled=?2,next_run_at=?3,updated_at=utc_now()
			WHERE job_id=?1`, id, !paused, common.TimeBind(due)); err != nil {
			return err
		}
		task.State, task.Due = nextState, due
		return transaction.AppendTaskUpdate(ctx, tx, task)
	})
	return task, err
}
