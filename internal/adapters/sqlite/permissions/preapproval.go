package permissions

import (
	"context"
	"database/sql"
	"errors"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	p "github.com/dearsprout/sprout/internal/security/review/permission"
	record "github.com/dearsprout/sprout/internal/shared/record"
)

func (d ApprovalDispatch) activatePreapproval(ctx context.Context, tx *common.Tx, id string, revision int64) error {
	g := d.Action.Preapproval
	if g == nil || g.Seconds < 1 || g.Seconds > p.PreapprovalMaxSeconds || g.Target == "" || g.Digest == [32]byte{} {
		return record.ErrInvalid
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO preapprovals(approval_id,work_id,target,target_sha256,policy_revision,input_seq,expires_at)
 SELECT approval_id,work_id,?3,?4,?5,?6,strftime('%Y-%m-%d %H:%M:%f',decided_at,'+'||?7||' seconds')||'000000+00:00' FROM active_approvals
 WHERE approval_id=?1 AND work_id=?2 AND status='consumed' AND action_name='permission.preapprove' AND decision='allow_once'`, id, d.Work.ID, g.Target, common.SHA256Bind(g.Digest[:]), revision, d.checkpoint.Offsets["1"], g.Seconds)
	if err == nil && common.Affected(res) != 1 {
		return record.ErrConflict
	}
	return err
}

func (d ApprovalDispatch) consumePreapproval(ctx context.Context, tx *common.Tx, revision int64) (*p.ApprovalFact, error) {
	a := d.Action
	if a.Name != "connector.invoke" || a.ConnectorMode == p.Deny || a.VoiceCallID != "" || a.Digest == [32]byte{} {
		return nil, nil
	}
	var id string
	err := tx.QueryRowContext(ctx, `UPDATE preapprovals SET consumed_action_key=?1 WHERE approval_id=(
 SELECT g.approval_id FROM preapprovals g JOIN active_approvals a USING(approval_id,work_id)
 WHERE g.work_id=?2 AND a.session_id=?3 AND a.status='consumed' AND a.decision='allow_once'
 AND g.target_sha256=?4 AND g.policy_revision=?5 AND g.input_seq=?6
 AND g.expires_at>utc_now() AND g.revoked_at IS NULL AND g.consumed_action_key IS NULL
 ORDER BY g.expires_at,g.approval_id LIMIT 1) RETURNING approval_id`, a.Key, d.Work.ID, d.Work.SessionID, common.SHA256Bind(a.Digest[:]), revision, d.checkpoint.Offsets["1"]).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	// Share the call-key fence used by model-reviewed operations.
	if _, err = tx.ExecContext(ctx, `INSERT INTO work_records(work_id,domain,payload_json) VALUES(?,'review_used:'||?,json_object('preapproval',?))`, d.Work.ID, a.Key, id); err != nil {
		return nil, err
	}
	fact := &p.ApprovalFact{ID: id, Decision: p.AllowOnce, Action: a.Name}
	err = tx.QueryRowContext(ctx, `SELECT decided_at FROM active_approvals WHERE approval_id=?`, id).Scan(common.TimeInto(&fact.DecidedAt))
	return fact, err
}

func (s *PermissionsStore) Preapprovals(ctx context.Context, session string) ([]p.Grant, error) {
	rows, err := s.Pool.QueryContext(ctx, `SELECT g.approval_id,g.work_id,g.target,g.expires_at FROM preapprovals g
 JOIN active_work_items w USING(work_id) JOIN permission_policy policy ON policy.singleton
 WHERE w.session_id=? AND w.status IN ('running','queued') AND g.expires_at>utc_now() AND g.consumed_action_key IS NULL AND g.revoked_at IS NULL AND g.policy_revision=policy.revision
 AND NOT EXISTS(SELECT 1 FROM work_inputs i WHERE i.work_id=g.work_id AND i.input_seq>g.input_seq)
 ORDER BY g.expires_at`, session)
	if err != nil {
		return nil, err
	}
	return common.CollectRows(rows, func(r common.Scanner) (p.Grant, error) {
		var g p.Grant
		err := r.Scan(&g.ID, &g.WorkID, &g.Operation, common.TimeInto(&g.ExpiresAt))
		return g, err
	})
}

func (s *PermissionsStore) RevokePreapproval(ctx context.Context, session, id string) error {
	return s.Write(ctx, func(tx *common.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE preapprovals SET revoked_at=utc_now() WHERE approval_id=?1 AND consumed_action_key IS NULL AND revoked_at IS NULL AND expires_at>utc_now()
 AND work_id IN(SELECT work_id FROM active_work_items WHERE session_id=?2 AND status IN ('running','queued'))`, id, session)
		if err == nil && common.Affected(res) != 1 {
			return record.ErrConflict
		}
		return err
	})
}

func (s *PermissionsStore) RevokeOnce(ctx context.Context, session, id string, revision int64) error {
	return s.Write(ctx, func(tx *common.Tx) error {
		a, err := transaction.ScanApproval(tx.QueryRowContext(ctx, `SELECT `+transaction.ApprovalFields+` FROM active_approvals WHERE session_id=? AND approval_id=? AND revision=? AND decision='allow_once'`, session, id, revision))
		if err != nil {
			return transaction.Missing(err)
		}
		if a.Status != p.Approved {
			return record.ErrConflict
		}
		return transitionApproval(ctx, tx, id, p.Approved, p.Revoked)
	})
}

func (s *PermissionsStore) ActiveApprovals(ctx context.Context, session string) (p.ApprovalList, error) {
	var out p.ApprovalList
	rows, err := s.Pool.QueryContext(ctx, `SELECT `+transaction.ApprovalFields+` FROM active_approvals WHERE session_id=? AND
 ((status='pending' AND expires_at>utc_now()) OR (status='approved' AND decision='allow_once' AND dispatch_expires_at>utc_now()))
 ORDER BY created_at,approval_id`, session)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		a, err := transaction.ScanApproval(rows)
		if err != nil {
			return out, err
		}
		if a.Status == p.Pending {
			out.Pending = append(out.Pending, a)
		} else {
			out.Recent = append(out.Recent, a)
		}
	}
	return out, rows.Err()
}

const liveWindows = `SELECT browser_run_id,origin,expires_at FROM active_browser_grants WHERE session_id=? AND expires_at>utc_now() ORDER BY expires_at,browser_run_id`

func windowGrant(row common.Scanner) (string, p.WindowGrant, error) {
	var id string
	var g p.WindowGrant
	err := row.Scan(&id, &g.Origin, common.TimeInto(&g.ExpiresAt))
	g.ID = p.SiteID(id + "\x00" + g.Origin + "\x00" + g.ExpiresAt.UTC().String())
	g.Origin = p.Origin(g.Origin)
	return id, g, err
}
func (s *PermissionsStore) WindowGrants(ctx context.Context, session string) ([]p.WindowGrant, error) {
	rows, err := s.Pool.QueryContext(ctx, liveWindows, session)
	if err != nil {
		return nil, err
	}
	return common.CollectRows(rows, func(row common.Scanner) (p.WindowGrant, error) { _, g, err := windowGrant(row); return g, err })
}

func (s *PermissionsStore) RevokeWindowGrant(ctx context.Context, session, id string) error {
	return s.Write(ctx, func(tx *common.Tx) error {
		rows, err := tx.QueryContext(ctx, liveWindows, session)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			window, g, err := windowGrant(rows)
			if err != nil {
				return err
			}
			if g.ID == id {
				if err := rows.Close(); err != nil {
					return err
				}
				_, err = tx.ExecContext(ctx, "DELETE FROM browser_grants WHERE session_id=? AND browser_run_id=?", session, window)
				return err
			}
		}
		if err := rows.Err(); err != nil {
			return err
		}
		return record.ErrNotFound
	})
}
