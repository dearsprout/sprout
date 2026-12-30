package schedules

import (
	appsstore "github.com/dearsprout/sprout/internal/adapters/sqlite/apps"
	deliverydata "github.com/dearsprout/sprout/internal/features/delivery/contract"

	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	schedulesdata "github.com/dearsprout/sprout/internal/features/schedules/contract"
	"github.com/dearsprout/sprout/internal/runtime/job"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func (s *SchedulesStore) CreateTask(ctx context.Context, task schedulesdata.Task) (schedulesdata.Task, error) {
	if err := s.Rules.Schedules.Normalize(&task, time.Now()); err != nil {
		return schedulesdata.Task{}, fmt.Errorf("%w: %v", recorderr.ErrInvalid, err)
	}
	if task.ID == "" {
		task.ID = recorderr.NewID()
	}
	task.State = "scheduled"
	err := s.Write(ctx, func(tx *common.Tx) error {
		existing, err := transaction.ScanTask(tx.QueryRowContext(ctx, transaction.TaskSelect+" WHERE j.job_id=?1", task.ID))
		if err == nil {
			if existing.SessionID != task.SessionID || existing.Mode != task.Mode ||
				existing.Title != task.Title || existing.Summary != task.Summary ||
				existing.Text != task.Text || existing.MaxRuns != task.MaxRuns || existing.PublicResearch != task.PublicResearch ||
				!SameTaskDeadline(existing.DeliveryDeadline, task.DeliveryDeadline) {
				return recorderr.ErrConflict
			}
			task = existing
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if err := transaction.RequireOpenSession(ctx, tx, task.SessionID); err != nil {
			return err
		}
		if err := transaction.InsertTask(ctx, tx, task); err != nil {
			return err
		}
		task, err = transaction.ScanTask(tx.QueryRowContext(ctx, transaction.TaskSelect+" WHERE j.job_id=?1", task.ID))
		if err != nil {
			return err
		}
		return transaction.AppendTaskUpdate(ctx, tx, task)
	})
	return task, err
}

func SameTaskDeadline(a, b *time.Time) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Equal(*b)
}

func (s *SchedulesStore) Tasks(ctx context.Context, sessionID string) ([]schedulesdata.Task, error) {
	rows, err := s.Pool.QueryContext(ctx, transaction.TaskSelect+" WHERE i.session_id=?1 AND i.archived_at IS NULL ORDER BY j.next_run_at,j.job_id", sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	tasks := []schedulesdata.Task{}
	for rows.Next() {
		task, err := transaction.ScanTask(rows)
		if err != nil {
			return nil, err
		}
		tasks = append(tasks, task)
	}
	return tasks, rows.Err()
}

func (s *SchedulesStore) UpdateTask(ctx context.Context, task schedulesdata.Task) (schedulesdata.Task, error) {
	if err := s.Rules.Schedules.Normalize(&task, time.Now()); err != nil {
		return schedulesdata.Task{}, fmt.Errorf("%w: %v", recorderr.ErrInvalid, err)
	}
	err := s.Write(ctx, func(tx *common.Tx) error {
		var limit int64
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(lim.max_runs,0) FROM active_job_inputs i
			LEFT JOIN job_run_limits lim USING(job_id)
			WHERE i.job_id=?1 AND i.session_id=?2 AND i.status IN ('scheduled','paused')`,
			task.ID, task.SessionID).Scan(&limit); err != nil {
			return transaction.Missing(err)
		}
		if task.MaxRuns != 0 && task.MaxRuns != limit || limit > 0 && s.Rules.Schedules.Kind(task) == "once" {
			return recorderr.ErrInvalid
		}
		tag, err := tx.ExecContext(ctx, `UPDATE job_inputs SET body=?3,interval_seconds=?4,kind=?5,delivery_expires_at=?6,title=?7,summary=?8
			WHERE job_id=?1 AND session_id=?2 AND status IN ('scheduled','paused') AND (NOT is_public_research OR ?5='followup')`,
			task.ID, task.SessionID, task.Text, task.Interval, task.Mode, common.TimeBind(task.DeliveryDeadline), task.Title, task.Summary)
		if err != nil {
			return err
		}
		if common.Affected(tag) == 0 {
			return recorderr.ErrNotFound
		}
		_, err = tx.ExecContext(ctx, `UPDATE jobs SET schedule_kind=?2,schedule_expression=?3,time_zone=?4,
			next_run_at=?5,updated_at=utc_now() WHERE job_id=?1`, task.ID, s.Rules.Schedules.Kind(task), task.Cron,
			task.TimeZone, common.TimeBind(task.Due))
		if err != nil {
			return err
		}
		task, err = transaction.ScanTask(tx.QueryRowContext(ctx, transaction.TaskSelect+" WHERE j.job_id=?1", task.ID))
		if err != nil {
			return err
		}
		return transaction.AppendTaskUpdate(ctx, tx, task)
	})
	return task, err
}

func (s *SchedulesStore) CancelTask(ctx context.Context, sessionID, id string) error {
	return s.Write(ctx, func(tx *common.Tx) error {
		tag, err := tx.ExecContext(ctx, `UPDATE job_inputs SET status='cancelled' WHERE job_id=?1 AND session_id=?2
			AND (status IN ('scheduled','paused') OR (status='done' AND (EXISTS
				(SELECT 1 FROM deliveries WHERE job_id=?1 AND status='pending') OR EXISTS
				(SELECT 1 FROM job_runs WHERE job_id=?1 AND status IN ('queued','running') AND request_id IS NOT NULL))))`, id, sessionID)
		if err != nil {
			return err
		}
		if common.Affected(tag) == 0 {
			var cancelled bool
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM active_job_inputs
				WHERE job_id=?1 AND session_id=?2 AND status='cancelled')`, id, sessionID).Scan(&cancelled); err != nil || cancelled {
				return err
			}
			return recorderr.ErrNotFound
		}
		if err := stopTaskSchedule(ctx, tx, id); err != nil {
			return err
		}
		return transaction.AppendTaskUpdate(ctx, tx, schedulesdata.Task{ID: id, SessionID: sessionID, State: "cancelled"})
	})
}

func stopTaskSchedule(ctx context.Context, tx *common.Tx, id string) error {
	if _, err := tx.ExecContext(ctx, "UPDATE jobs SET is_enabled=false,updated_at=utc_now() WHERE job_id=?1", id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE deliveries SET status='cancelled',updated_at=utc_now()
		WHERE job_id=?1 AND status='pending'`, id); err != nil {
		return err
	}
	return cancelScheduledWork(ctx, tx, id)
}

func (s *SchedulesStore) RunTask(ctx context.Context, sessionID, id, key string) error {
	return s.Write(ctx, func(tx *common.Tx) error {
		task, err := transaction.ScanTask(tx.QueryRowContext(ctx, transaction.TaskSelect+" WHERE j.job_id=?1 AND i.session_id=?2", id, sessionID))
		if err != nil {
			return transaction.Missing(err)
		}
		if task.ArchivedAt != nil {
			return recorderr.ErrConflict
		}
		if task.State == "cancelled" {
			var cancelled bool
			if err := tx.QueryRowContext(ctx, `SELECT status='cancelled' FROM active_job_inputs WHERE job_id=?1`, id).Scan(&cancelled); err != nil {
				return err
			}
			if cancelled {
				return recorderr.ErrConflict
			}
		}
		if key == "" {
			key = recorderr.NewID()
		}
		// 任务可在提醒与跟进之间切换。重试时先核对两种运行记录，再检查是否有其他活跃跟进。
		reminderID, followupID := "manual:"+key, "manual:"+task.ID+":"+key
		var replay bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM job_runs
			WHERE job_id=?1 AND job_run_id IN (?2,?3))`, task.ID, reminderID, followupID).Scan(&replay); err != nil || replay {
			return err
		}
		runID := reminderID
		if task.Mode == schedulesdata.TaskFollowup {
			runID = followupID
		}
		now := time.Now().UTC()
		return recordRun(ctx, tx, task, runID, "manual", now, now)
	})
}

func (s *SchedulesStore) Tick(ctx context.Context, now time.Time) error {
	ctx, err := transaction.FreshDueScheduledReads(ctx, s.DB, now)
	if err != nil {
		return err
	}
	if err := s.Write(ctx, func(tx *common.Tx) error {
		// Settle expired recoveries before advancing a recurring schedule.
		if err := transaction.ExpireScheduledRecoveries(ctx, tx, now); err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, transaction.TaskSelect+` WHERE j.is_enabled AND i.archived_at IS NULL AND j.next_run_at<=?1
			AND EXISTS (SELECT 1 FROM active_sessions s WHERE s.session_id=i.session_id AND s.archived_at IS NULL)
			AND (i.kind<>'followup' OR j.schedule_kind<>'once' OR NOT EXISTS (
				SELECT 1 FROM job_runs WHERE job_id=j.job_id AND status IN ('queued','running')
				UNION ALL SELECT 1 FROM deliveries WHERE job_id=j.job_id AND status='pending'
			))
			ORDER BY j.next_run_at,j.job_id LIMIT 100`, common.TimeBind(now))
		if err != nil {
			return err
		}
		tasks, err := common.CollectRows(rows, func(row common.Scanner) (schedulesdata.Task, error) { return transaction.ScanTask(row) })
		if err != nil {
			return err
		}
		for _, task := range tasks {
			if task.MaxRuns > 0 {
				if err := tickLimitedTask(ctx, tx, task, now); err != nil {
					return err
				}
				continue
			}
			runID := scheduledTaskRunID(task)
			if err := recordRun(ctx, tx, task, runID, "scheduled", task.Due, now); err != nil {
				return err
			}
			next := task.Due
			switch {
			case task.Cron != "":
				next, err = job.NextCron(task.Cron, task.TimeZone, now)
				if err != nil {
					return err
				}
			case task.Interval > 0:
				interval := time.Duration(task.Interval) * time.Second
				next = task.Due.Add((now.Sub(task.Due)/interval + 1) * interval)
			default:
				if _, err := tx.ExecContext(ctx, "UPDATE job_inputs SET status='done' WHERE job_id=?1", task.ID); err != nil {
					return err
				}
			}
			if _, err := tx.ExecContext(ctx, `UPDATE jobs SET is_enabled=?2,next_run_at=?3,
				last_run_at=?4,last_success_at=CASE WHEN ?5 THEN last_success_at ELSE ?4 END,
				last_status=CASE WHEN ?5 THEN last_status ELSE 'succeeded' END,updated_at=utc_now() WHERE job_id=?1`,
				task.ID, task.Cron != "" || task.Interval > 0, common.TimeBind(next), common.TimeBind(now), task.Mode == schedulesdata.TaskFollowup); err != nil {
				return err
			}
			if err := transaction.AppendCurrentTaskUpdate(ctx, tx, task.ID); err != nil {
				return err
			}
		}
		return transaction.DispatchDue(ctx, tx, now)
	}); err != nil {
		return err
	}
	return (&appsstore.AppsStore{DB: s.DB}).TickDynamicAppSchedules(ctx, now)
}

func recordRun(ctx context.Context, tx *common.Tx, t schedulesdata.Task, id, reason string, due, now time.Time) error {
	if t.Mode == schedulesdata.TaskFollowup {
		return queueScheduledFollowup(ctx, tx, t, id, reason, due, now)
	}
	n := due.UnixMilli()
	if reason == "manual" || t.MaxRuns > 0 {
		var err error
		n, err = availableTaskRunSlot(ctx, tx, t, reason, due)
		if err != nil {
			return err
		}
		due = time.UnixMilli(n)
	}
	tag, err := tx.ExecContext(ctx, `INSERT INTO job_runs(job_run_id,job_id,scheduled_at,trigger_kind,started_at,finished_at,status)
		VALUES(?1,?2,?3,?4,?5,?5,'succeeded') ON CONFLICT DO NOTHING`, id, t.ID, common.TimeBind(due), reason, common.TimeBind(now))
	if err != nil || common.Affected(tag) == 0 {
		return err
	}
	if t.MaxRuns == 0 && reason == "scheduled" && tx.Rules.Schedules.Kind(t) != "once" {
		var pending bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM deliveries WHERE job_id=?1 AND status='pending')`, t.ID).Scan(&pending); err != nil || pending {
			return err
		}
	}
	item := deliverydata.Delivery{SessionID: t.SessionID, Text: t.Text}
	if reason == "scheduled" && tx.Rules.Schedules.Kind(t) == "once" {
		item.ExpiresAt = t.DeliveryDeadline
		if item.ExpiresAt == nil {
			expiry := due.Add(deliverydata.ReminderCatchupWindow)
			item.ExpiresAt = &expiry
		}
	}
	if err := transaction.Enqueue(ctx, tx, id, t.ID, id, item, "pending", now); err != nil {
		return err
	}
	if reason == "manual" {
		return transaction.AppendCurrentTaskUpdate(ctx, tx, t.ID)
	}
	return nil
}
