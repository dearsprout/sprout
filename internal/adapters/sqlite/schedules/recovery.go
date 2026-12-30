package schedules

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
)

// DeferScheduledInference releases the lease without completing the Work or
// recreating its inputs. The next claim resumes the same failed model step.
func (s *SchedulesStore) DeferScheduledInference(ctx context.Context, work workdata.Work, failure string) (bool, error) {
	if work.Kind != workdata.KindResearch || !work.Scheduled {
		return false, nil
	}
	queued := false
	err := s.Write(ctx, func(tx *common.Tx) error {
		if _, err := transaction.AssertLease(ctx, tx, work); err != nil {
			return err
		}
		cp, items, found, err := common.LoadRun(ctx, tx, work.ID)
		if err != nil || !found {
			return err
		}
		if !cp.ReopenProviderInference(items) {
			return nil
		}

		var task string
		var attempt int
		var deadline time.Time
		err = tx.QueryRowContext(ctx, `SELECT r.job_id,r.attempt_count,`+transaction.ScheduledRecoveryDeadline+`
			FROM `+transaction.ScheduledRecoveryTables+`
			WHERE r.request_id=?1 AND r.status='running' AND r.trigger_kind='scheduled'
			AND i.session_id=?2 AND i.kind='followup' AND i.archived_at IS NULL AND i.status<>'cancelled'
			AND NOT EXISTS (SELECT 1 FROM deliveries WHERE source_run_id=r.job_run_id)
			AND NOT EXISTS (SELECT 1 FROM chat_events WHERE request_id=?1 AND kind='message' AND visibility IN ('visible','public'))
			AND NOT EXISTS (SELECT 1 FROM run_call_receipts WHERE run_id=?1 AND
				(NOT is_replayable OR coalesce(result_json->>'Status','') NOT IN ('completed','failed','not_dispatched')
				 OR coalesce(result_json->>'Effect','')<>''))`,
			work.ID, work.SessionID).Scan(&task, &attempt, common.TimeInto(&deadline))
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		delay := s.Rules.Schedules.RecoveryDelay(attempt)
		if delay <= 0 {
			return nil
		}
		// Round up to the next whole UTC second so a claim is never early.
		notBefore := time.Now().Add(delay + time.Second - time.Nanosecond).Truncate(time.Second)
		if !notBefore.Before(deadline) {
			return nil
		}

		if err := common.CommitRun(ctx, tx, work.ID, work.ID, nil, cp); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE job_runs SET status='queued',
			next_attempt_at=?2,recovery_backoff_seconds=?3,error_text=?4 WHERE request_id=?1`,
			work.ID, common.TimeBind(notBefore), int64(delay/time.Second), failure); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE jobs SET last_status='queued',updated_at=utc_now() WHERE job_id=?`, task); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE work_items SET status='queued',phase='schedule_recovery',
			lease_owner_id=NULL,updated_at=utc_now() WHERE work_id=?`, work.ID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE work_executions SET lease_expires_at=NULL WHERE work_id=?`, work.ID); err != nil {
			return err
		}
		if err := transaction.AppendCurrentTaskUpdate(ctx, tx, task); err != nil {
			return err
		}
		if err := transaction.QueueActivity(ctx, tx, work.ID); err != nil {
			return err
		}
		queued = true
		return transaction.AppendEvent(ctx, tx, work.SessionID, work.ID, "work.queued", "", "", nil)
	})
	return queued && err == nil, err
}
