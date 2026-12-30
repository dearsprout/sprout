package transaction

import (
	"context"
	"database/sql"
	"errors"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func StartScheduledRun(ctx context.Context, tx *common.Tx, workID string) error {
	var taskID string
	err := tx.QueryRowContext(ctx, `UPDATE job_runs SET status='running',
		attempt_count=attempt_count+(next_attempt_at IS NOT NULL),next_attempt_at=NULL,error_text=NULL,
		started_at=COALESCE(started_at,utc_now())
		WHERE request_id=?1 AND status IN ('pending','queued') RETURNING job_id`, workID).Scan(&taskID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	return AppendCurrentTaskUpdate(ctx, tx, taskID)
}

func ScheduledDelivery(ctx context.Context, tx *common.Tx, work workdata.Work) (jobID, runID string, err error) {
	err = tx.QueryRowContext(ctx, `SELECT r.job_id,r.job_run_id FROM job_runs r JOIN active_job_inputs i USING(job_id)
		WHERE r.request_id=?1 AND i.session_id=?2 AND i.archived_at IS NULL AND i.status<>'cancelled'`, work.ID, work.SessionID).Scan(&jobID, &runID)
	if errors.Is(err, sql.ErrNoRows) {
		err = recorderr.ErrNotFound
	}
	return
}

func finishScheduledRun(ctx context.Context, tx *common.Tx, id, status, result, failure string) error {
	if status == "completed" {
		status = "succeeded"
	}
	var taskID string
	err := tx.QueryRowContext(ctx, `UPDATE job_runs SET status=?2,next_attempt_at=NULL,finished_at=utc_now(),result_summary=NULLIF(?3,''),error_text=NULLIF(?4,'') WHERE request_id=?1 RETURNING job_id`, id, status, result, failure).Scan(&taskID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE jobs SET last_status=?2,last_success_at=CASE WHEN ?2='succeeded' THEN utc_now() ELSE last_success_at END WHERE job_id=?1`, taskID, status); err != nil {
		return err
	}

	return AppendCurrentTaskUpdate(ctx, tx, taskID)
}
