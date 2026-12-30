package permissions

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	permissions "github.com/dearsprout/sprout/internal/security/review/permission"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

const listedApprovals = `SELECT ` + transaction.ApprovalPageFields + ` FROM active_approvals a
 JOIN (SELECT session_id owner,title session_title,kind session_kind FROM active_session_settings) p ON p.owner=a.session_id
 WHERE `
const pendingApprovals = `status='pending' AND expires_at>?1 ORDER BY created_at,approval_id`
const recentApprovals = `NOT(status='pending' AND expires_at>?1)`
const olderApprovals = ` AND (created_at,approval_id)<(?,?)`
const approvalOrder = ` ORDER BY created_at DESC,approval_id DESC LIMIT ?`

func (s *PermissionsStore) Approvals(ctx context.Context, sessionID, before string, limit int) (permissions.ApprovalList, error) {
	result := permissions.ApprovalList{Pending: []permissions.Approval{}, Recent: []permissions.Approval{}}
	tx, err := s.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return result, common.ReadError(ctx, "approvals.begin", err)
	}
	defer func() { _ = tx.Rollback() }()
	result.Seq, err = transaction.PanelSeq(ctx, tx)
	if err != nil {
		return result, common.ReadError(ctx, "approvals.sequence", err)
	}
	selectApprovals := listedApprovals
	args := []any{common.TimeBind(time.Now())}
	if sessionID != "" {
		var exists bool
		if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM active_sessions WHERE session_id=?)`, sessionID).Scan(&exists); err != nil {
			return result, common.ReadError(ctx, "approvals.session", err)
		}
		if !exists {
			return result, recorderr.ErrNotFound
		}
		selectApprovals += "a.session_id=?2 AND "
		args = append(args, sessionID)
	}
	// Pending items have no cursor. Do not silently truncate them at 100.
	rows, err := tx.QueryContext(ctx, selectApprovals+pendingApprovals, args...)
	if err != nil {
		return result, common.ReadError(ctx, "approvals.pending", err)
	}
	result.Pending, err = common.CollectRows(rows, transaction.ScanListedApproval)
	if err != nil {
		return result, common.ReadError(ctx, "approvals.scan_pending", err)
	}
	query := selectApprovals + recentApprovals
	if before != "" {
		var at string
		if err = tx.QueryRowContext(ctx, `SELECT CAST(created_at AS TEXT) FROM active_approvals WHERE approval_id=?2 AND (?1='' OR session_id=?1)`, sessionID, before).Scan(&at); err != nil {
			return result, common.ReadError(ctx, "approvals.cursor", transaction.Missing(err))
		}
		query += olderApprovals
		args = append(args, at, before)
	}
	limit = min(max(limit, 1), 100)
	rows, err = tx.QueryContext(ctx, query+approvalOrder, append(args, limit+1)...)
	if err != nil {
		return result, common.ReadError(ctx, "approvals.recent", err)
	}
	recent, err := common.CollectRows(rows, transaction.ScanListedApproval)
	if err != nil {
		return result, common.ReadError(ctx, "approvals.scan_recent", err)
	}
	if len(recent) > limit {
		recent = recent[:limit]
		result.NextCursor = recent[len(recent)-1].ID
	}
	result.Recent = recent
	return result, common.ReadError(ctx, "approvals.commit", tx.Commit())
}

func (s *PermissionsStore) DecideApproval(ctx context.Context, id string, change permissions.Decision) (permissions.Approval, error) {
	var result permissions.Approval
	if change.SessionID == "" || change.Revision < 1 || !permissions.ValidDecision(change.Decision) {
		return result, recorderr.ErrInvalid
	}
	next := permissions.Denied
	if change.Decision != permissions.Deny {
		next = permissions.Approved
	}
	err := s.Write(ctx, func(tx *common.Tx) error {
		var err error
		existing, err := transaction.ScanApproval(tx.QueryRowContext(ctx, `SELECT `+transaction.ApprovalFields+` FROM active_approvals WHERE approval_id=?1 AND session_id=?2`, id, change.SessionID))
		if err != nil {
			return transaction.Missing(err)
		}
		if !slices.Contains(permissions.Decisions(existing.Category, existing.Action), change.Decision) {
			return recorderr.ErrInvalid
		}
		result, err = transaction.ScanApproval(tx.QueryRowContext(ctx, `UPDATE approvals SET status=?4,revision=revision+1,updated_at=utc_now(),
			decision=?5,decided_at=utc_now(),dispatch_expires_at=CASE WHEN ?4='approved' THEN (strftime('%Y-%m-%d %H:%M:%f', 'now', (+?6) || ' seconds') || '000000+00:00') END
			WHERE approval_id=?1 AND session_id=?2 AND revision=?3 AND status='pending' AND expires_at>utc_now()
			RETURNING `+transaction.ApprovalFields, id, change.SessionID, change.Revision, next, change.Decision, int64(permissions.DispatchLifetime/time.Second)))
		if errors.Is(err, sql.ErrNoRows) {
			result, err = transaction.ScanApproval(tx.QueryRowContext(ctx, `SELECT `+transaction.ApprovalFields+` FROM active_approvals
				WHERE approval_id=?1 AND session_id=?2`, id, change.SessionID))
			if err != nil {
				return transaction.Missing(err)
			}
			if result.Decision == change.Decision {
				return nil
			}
			return recorderr.ErrConflict
		}
		if err != nil {
			return err
		}
		if err := persistBrowserDecision(ctx, tx, result); err != nil {
			return err
		}
		return transaction.ReleaseApproval(ctx, tx, result)
	})
	return result, err
}

func (s *PermissionsStore) GetApproval(ctx context.Context, session, id string) (permissions.Approval, error) {
	if session == "" || id == "" {
		return permissions.Approval{}, recorderr.ErrInvalid
	}
	a, err := transaction.ScanApproval(s.Pool.QueryRowContext(ctx, `SELECT `+transaction.ApprovalFields+` FROM active_approvals WHERE session_id=?1 AND approval_id=?2`, session, id))
	return a, transaction.Missing(err)
}

func (s *PermissionsStore) CancelPendingApproval(ctx context.Context, session, id string, revision int64) error {
	if session == "" || id == "" || revision < 1 {
		return recorderr.ErrInvalid
	}
	return s.Write(ctx, func(tx *common.Tx) error {
		a, err := transaction.ScanApproval(tx.QueryRowContext(ctx, `SELECT `+transaction.ApprovalFields+` FROM active_approvals WHERE session_id=?1 AND approval_id=?2`, session, id))
		if err != nil {
			return transaction.Missing(err)
		}
		if a.Status == permissions.Revoked && a.Revision == revision+1 {
			return nil
		}
		if a.Status != permissions.Pending || a.Revision != revision {
			return recorderr.ErrConflict
		}
		return transitionApproval(ctx, tx, id, permissions.Pending, permissions.Revoked)
	})
}

// ConsumedApproval recovers the decision when dispatch was committed but its
// receipt was interrupted. It says nothing about the outcome of the action.
func (s *PermissionsStore) ConsumedApproval(ctx context.Context, session, work, key string) (*permissions.ApprovalFact, error) {
	var fact permissions.ApprovalFact
	err := s.Pool.QueryRowContext(ctx, `SELECT approval_id,decision,decided_at,action_name FROM active_approvals
        WHERE session_id=? AND work_id=? AND action_key=? AND status='consumed'`, session, work, key).
		Scan(&fact.ID, &fact.Decision, common.TimeInto(&fact.DecidedAt), &fact.Action)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	fact.DecidedAt = fact.DecidedAt.UTC()
	return &fact, nil
}
