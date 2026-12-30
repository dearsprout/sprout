package transaction

import (
	"context"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	permissions "github.com/dearsprout/sprout/internal/security/review/permission"
)

func ReleaseApproval(ctx context.Context, tx *common.Tx, approval permissions.Approval) error {
	result, err := tx.ExecContext(ctx, `UPDATE work_executions SET approval_id=NULL,approval_expires_at=NULL WHERE work_id=?1 AND approval_id=?2`, approval.WorkID, approval.ID)
	if err != nil {
		return err
	}
	if common.Affected(result) > 0 {
		if _, err = tx.ExecContext(ctx, `UPDATE work_items SET updated_at=utc_now() WHERE work_id=?1`, approval.WorkID); err != nil {
			return err
		}
		if err = QueueActivity(ctx, tx, approval.WorkID); err != nil {
			return err
		}
	}

	return AppendApprovalUpdate(ctx, tx, approval)
}
