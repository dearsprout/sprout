package transaction

import (
	"context"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	dynamicdata "github.com/dearsprout/sprout/internal/features/apps/dynamic/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func AdvancePermissionRevision(ctx context.Context, tx *common.Tx, revision int64) error {
	tag, err := tx.ExecContext(ctx, `UPDATE permission_policy SET revision=revision+1 WHERE singleton AND revision=?1`, revision)
	if err == nil && common.Affected(tag) == 0 {
		return recorderr.ErrConflict
	}
	return err
}

func RequireDynamicPublicSearchPermission(ctx context.Context, tx *common.Tx, appID, scheduleID, callID string) error {
	var blocked bool
	err := tx.QueryRowContext(ctx, `SELECT r.is_public_search_revoked OR EXISTS(
		SELECT 1 FROM active_app_public_search_rules WHERE app_id=?1 AND schedule_id IN ('',?2) AND mode='deny')
		FROM active_app_schedule_runs r WHERE r.app_id=?1 AND r.schedule_id=?2 AND r.action_id=?3`,
		appID, scheduleID, callID).Scan(&blocked)
	if err != nil {
		return err
	}
	if blocked {
		return dynamicdata.ErrPublicSearchDenied
	}
	return nil
}
