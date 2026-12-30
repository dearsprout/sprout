package transaction

import (
	"context"
	"database/sql"
	"errors"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	feeddata "github.com/dearsprout/sprout/internal/features/feed/contract"
)

func ExpireFeedWireJobs(ctx context.Context, tx *common.Tx) error {
	var id string
	err := tx.QueryRowContext(ctx, `SELECT work_id FROM feed_continuation_batches
		WHERE work_id IS NOT NULL AND finished_at IS NULL AND lease_expires_at<=utc_now() AND NOT EXISTS (SELECT 1 FROM active_work_items w WHERE w.work_id=feed_continuation_batches.work_id AND w.phase='model_paused')`).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	return CancelWork(ctx, tx, id)
}

func StartFeedWireJob(ctx context.Context, tx *common.Tx, id string) error {
	_, err := tx.ExecContext(ctx, `UPDATE feed_continuation_batches
		SET started_at=utc_now(), run_expires_at=(strftime('%Y-%m-%d %H:%M:%f', 'now', (+?2/1000.0) || ' seconds') || '000000+00:00'),
		    lease_expires_at=(strftime('%Y-%m-%d %H:%M:%f', 'now', (+?2/1000.0) || ' seconds') || '000000+00:00')
		WHERE work_id=?1 AND finished_at IS NULL AND started_at IS NULL`, id, feeddata.WireRunBudget.Milliseconds())
	return err
}

func FinishFeedWireJob(ctx context.Context, tx *common.Tx, id, status, reason string) error {
	if status == "cancelled" {
		reason = "interrupted"
	} else if status == "failed" || !feeddata.ValidWireReason(reason) {
		reason = "failed"
	}
	_, err := tx.ExecContext(ctx, `UPDATE feed_continuation_batches AS b SET finished_at=utc_now(),reason=CASE
		  WHEN ?2='complete' AND NOT EXISTS (SELECT 1 FROM feed_continuation_receipts WHERE batch_id=b.batch_id) THEN 'quiet'
		  WHEN ?2='quiet' AND EXISTS (SELECT 1 FROM feed_continuation_receipts WHERE batch_id=b.batch_id) THEN 'complete'
		  ELSE ?2 END
		WHERE work_id=?1 AND finished_at IS NULL`, id, reason)
	return err
}
