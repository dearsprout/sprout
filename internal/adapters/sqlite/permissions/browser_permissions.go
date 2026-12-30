package permissions

import (
	"context"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	permissions "github.com/dearsprout/sprout/internal/security/review/permission"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func persistBrowserDecision(ctx context.Context, tx *common.Tx, a permissions.Approval) error {
	if a.Category != permissions.Websites {
		return nil
	}
	switch a.Decision {
	case permissions.AllowAlways:
		if _, err := tx.ExecContext(ctx, `UPDATE permission_sites SET mode='allow',updated_at=utc_now() WHERE origin=?1`, a.Origin); err != nil {
			return err
		}
	case permissions.AllowForTask, permissions.AllowAllWebForTask:
		origin := a.Origin
		if a.Decision == permissions.AllowAllWebForTask {
			origin = "*"
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO browser_task_grants(grant_id,session_id,work_id,origin) VALUES(?1,?2,?3,?4) ON CONFLICT(session_id,work_id,origin) DO NOTHING`, recorderr.NewID(), a.SessionID, a.WorkID, origin); err != nil {
			return err
		}
	default:
		return nil
	}
	_, err := tx.ExecContext(ctx, `UPDATE permission_policy SET revision=revision+1 WHERE singleton`)
	return err
}
