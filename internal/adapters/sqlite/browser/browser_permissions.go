package browser

import (
	"context"
	"database/sql"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	permissions "github.com/dearsprout/sprout/internal/security/review/permission"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func (s *BrowserStore) BrowserGrants(ctx context.Context, session string) (permissions.BrowserGrantList, error) {
	out := permissions.BrowserGrantList{Grants: []permissions.BrowserGrant{}}
	tx, err := s.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return out, common.ReadError(ctx, "grants.begin", err)
	}
	defer tx.Rollback()
	if err = tx.QueryRowContext(ctx, `SELECT revision FROM permission_policy WHERE singleton`).Scan(&out.Revision); err != nil {
		return out, common.ReadError(ctx, "grants.revision", err)
	}
	rows, err := tx.QueryContext(ctx, `SELECT g.grant_id,g.session_id,g.work_id,g.origin,g.created_at FROM active_browser_task_grants g JOIN active_work_items w ON w.work_id=g.work_id WHERE g.session_id=?1 AND w.session_id=g.session_id AND w.status IN ('running','queued') ORDER BY g.created_at,g.grant_id`, session)
	if err != nil {
		return out, common.ReadError(ctx, "grants.query", err)
	}
	out.Grants, err = common.CollectRows(rows, func(row common.Scanner) (permissions.BrowserGrant, error) {
		var g permissions.BrowserGrant
		err := row.Scan(&g.ID, &g.SessionID, &g.WorkID, &g.Origin, common.TimeInto(&g.CreatedAt))
		g.Scope = "task_site"
		if g.Origin == "*" {
			g.Scope = "task_web"
		}
		return g, err
	})
	if err != nil {
		return out, common.ReadError(ctx, "grants.rows", err)
	}
	return out, common.ReadError(ctx, "grants.commit", tx.Commit())
}

func (s *BrowserStore) RevokeBrowserGrant(ctx context.Context, session, id string, revision int64) error {
	if session == "" || id == "" || revision < 1 {
		return recorderr.ErrInvalid
	}
	return s.Write(ctx, func(tx *common.Tx) error {
		if err := transaction.AdvancePermissionRevision(ctx, tx, revision); err != nil {
			return err
		}
		var work string
		if err := tx.QueryRowContext(ctx, `DELETE FROM browser_task_grants WHERE grant_id=?1 AND session_id=?2 RETURNING work_id`, id, session).Scan(&work); err != nil {
			return transaction.Missing(err)
		}
		// A task grant also produced window read grants. Revoke these together.
		if _, err := tx.ExecContext(ctx, `DELETE FROM browser_grants WHERE session_id=?1 AND browser_run_id IN(SELECT browser_run_id FROM active_browser_runs WHERE session_id=?1 AND work_id=?2)`, session, work); err != nil {
			return err
		}
		return transaction.RevokeApprovals(ctx, tx, work, "")
	})
}
