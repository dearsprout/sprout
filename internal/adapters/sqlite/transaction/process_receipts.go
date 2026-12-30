package transaction

import (
	"context"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

const ProcessWaitPhase = "waiting_process"

func CheckProcessResultSequence(ctx context.Context, tx *common.Tx, work workdata.Work, sequence int64) error {
	var pending bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM process_receipts WHERE work_id=?1 AND status='delivered' AND received_seq>?2)`, work.ID, sequence).Scan(&pending)
	if err == nil && pending {
		return workdata.ErrProcessResultPending
	}
	return err
}

// checkProcessFinish also prevents a direct Store.Finish caller from bypassing
// pending obligations. Failure/cancellation may still close a turn; later host
// receipts are retained as discarded rather than reviving it.
func CheckProcessFinish(ctx context.Context, tx *common.Tx, work workdata.Work) error {
	var seq int64
	if err := tx.QueryRowContext(ctx, "SELECT COALESCE((checkpoint_json->>'processResultSeq'),0) FROM work_executions WHERE work_id=?1", work.ID).Scan(&seq); err != nil {
		return err
	}
	if err := CheckProcessResultSequence(ctx, tx, work, seq); err != nil {
		return err
	}
	var pending bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM process_receipts WHERE work_id=?1 AND status='pending')", work.ID).Scan(&pending); err != nil {
		return err
	}
	if pending {
		return recorderr.ErrConflict
	}
	return nil
}
