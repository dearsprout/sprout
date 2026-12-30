package permissions

import (
	"context"
	"database/sql"
	"encoding/json"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	p "github.com/dearsprout/sprout/internal/security/review/permission"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

// Close the read snapshot before model I/O. A card or a recorded outcome
// for this exact key must go straight to the transaction, without re-review.
func (s *PermissionsStore) ReadDispatchFacts(ctx context.Context, work workdata.Work, a p.Action) (p.Facts, bool, error) {
	tx, err := s.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return p.Facts{}, false, err
	}
	defer tx.Rollback()
	if _, err = transaction.AssertLease(ctx, tx, work); err != nil {
		return p.Facts{}, false, err
	}
	var belongs, prior bool
	err = tx.QueryRowContext(ctx, `SELECT session_id=?2,
		EXISTS(SELECT 1 FROM active_approvals WHERE work_id=?1 AND action_key=?3)
		OR EXISTS(SELECT 1 FROM work_records WHERE work_id=?1 AND domain='review_used:'||?3)
		FROM active_work_items WHERE work_id=?1`, work.ID, work.SessionID, a.Key).Scan(&belongs, &prior)
	if err != nil {
		return p.Facts{}, false, err
	}
	if !belongs {
		return p.Facts{}, false, recorderr.ErrNotFound
	}
	policy, err := readPermissionPolicy(tx.QueryRowContext(ctx, permissionPolicy))
	if err != nil {
		return p.Facts{}, false, err
	}
	f, blocked, err := dispatchFacts(ctx, tx, work, a, policy, s.WebsiteMatcher)
	return f, prior || blocked, err
}

// Read identical scope history and grants for preflight and dispatch. A
// revocation or expiry is never presented to the model as a user refusal.
func dispatchFacts(ctx context.Context, tx *common.Tx, work workdata.Work, a p.Action, policy p.Snapshot, matcher p.WebsiteMatcher) (p.Facts, bool, error) {
	f := p.Facts{PolicyRevision: policy.Revision, Defaults: policy.Defaults}
	var invalid bool
	action, scope := p.ApprovalAction(a), a.ScopeID
	err := tx.QueryRowContext(ctx, `SELECT count(*) FILTER (WHERE status='denied')>0,
		count(*) FILTER (WHERE status IN ('expired','revoked') OR
			(status='pending' AND expires_at<=utc_now()) OR
			(status='approved' AND dispatch_expires_at<=utc_now()))>0
		FROM active_approvals WHERE work_id=? AND action_name=? AND origin=? AND category=? AND scope_id=?
		AND action_key<>? AND NOT is_superseded_by_work_input`,
		work.ID, action, a.Origin, a.Category, scope, a.Key).Scan(&f.PreviouslyDenied, &invalid)
	if err != nil {
		return f, false, err
	}
	unattended := work.ApprovalSubject().Unattended || a.BackgroundConnectorRead
	if a.Category == p.Websites {
		err = transaction.ReadWebsiteFacts(ctx, tx, work.SessionID, work.ID, a.Origin, a.WindowID, unattended, &f, matcher)
	} else {
		f = f.ForTask(unattended && !(work.BackgroundCommand() && a.Category == p.Exec))
		if a.Category == p.Exec {
			err = tx.QueryRowContext(ctx, "SELECT exec_mode FROM permission_policy WHERE singleton").Scan(&f.ExecMode)
		}
	}
	if err == nil && work.BackgroundCommand() && a.Category == p.Exec {
		err = tx.QueryRowContext(ctx, `SELECT coalesce((SELECT payload_json->>'denial' FROM work_records WHERE work_id=? AND domain=?),''),
 EXISTS(SELECT 1 FROM active_approvals WHERE work_id IN (?,?) AND status='denied' AND category='exec' AND scope_id='exec' AND NOT is_superseded_by_work_input)`, work.ID, commandDenialDomain(a), work.ID, work.CommandCreator).Scan(&f.ExecDenial, &f.PreviouslyDenied)
		return f, invalid || f.ExecDenial != "", err
	}
	return f, invalid || f.PreviouslyDenied && !f.Defaults.Level.IgnoresOverrides(), err
}

func commandDenialDomain(a p.Action) string {
	var invocation struct{ Command, Workdir string }
	if json.Unmarshal([]byte(a.Arguments), &invocation) != nil {
		return "exec_denied:" + common.SHA256Hex([]byte(a.Arguments))
	}
	raw, _ := json.Marshal(invocation)
	return "exec_denied:" + common.SHA256Hex(raw)
}
