package permissions

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	security "github.com/dearsprout/sprout/internal/security/review"
	p "github.com/dearsprout/sprout/internal/security/review/permission"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	"net/url"
	"time"
)

// ReviewEgress waits outside transactions. This approval never creates a site,
// task or window grant, and is consumed by this exact in-flight request only.
func (s *PermissionsStore) ReviewEgress(ctx context.Context, scope security.Scope, input security.OutboundInput, reason string) error {
	if scope.SessionID == "" || scope.WorkID == "" {
		return &security.Error{Purpose: "network_egress", Reason: "human_review_unavailable"}
	}
	u, err := url.Parse(input.URL)
	if err != nil || u.Host == "" {
		return recorderr.ErrInvalid
	}
	origin := u.Scheme + "://" + u.Host
	raw, err := json.Marshal(input)
	if err != nil {
		return err
	}
	digest := sha256.Sum256(raw)
	id := recorderr.NewID()
	err = s.Write(ctx, func(tx *common.Tx) error {
		var active bool
		if err := tx.QueryRowContext(ctx, `SELECT status IN ('running','queued') FROM active_work_items WHERE work_id=?1 AND session_id=?2`, scope.WorkID, scope.SessionID).Scan(&active); err != nil {
			return transaction.Missing(err)
		}
		if !active {
			return recorderr.ErrConflict
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO permission_sites(origin,site_id) VALUES(?1,?2) ON CONFLICT DO NOTHING`, origin, p.SiteID(origin)); err != nil {
			return err
		}
		label := "检测到外发风险"
		if reason == "model_error" {
			label = "外发检查暂不可用"
		}
		summary := fmt.Sprintf("%s：%s。仅允许当前请求，不修改网站授权。", label, origin)
		_, err := tx.ExecContext(ctx, `INSERT INTO approvals(approval_id,session_id,work_id,action_key,action_sha256,action_name,origin,summary,expires_at,category,scope_id) VALUES(?1,?2,?3,?4,?5,'security.network_egress',?6,?7,(strftime('%Y-%m-%d %H:%M:%f','now','+300 seconds') || '000000+00:00'),'websites','')`, id, scope.SessionID, scope.WorkID, "egress:"+id, common.SHA256Bind(digest[:]), origin, summary)
		if err != nil {
			return err
		}
		a, err := transaction.ScanApproval(tx.QueryRowContext(ctx, `SELECT `+transaction.ApprovalFields+` FROM active_approvals WHERE approval_id=?1`, id))
		if err != nil {
			return err
		}
		return transaction.AppendApprovalUpdate(ctx, tx, a)
	})
	if err != nil {
		return err
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()
		_ = s.Write(cleanup, func(tx *common.Tx) error {
			a, err := transaction.ScanApproval(tx.QueryRowContext(cleanup, `UPDATE approvals SET status='revoked',revision=revision+1,updated_at=utc_now() WHERE approval_id=?1 AND status IN('pending','approved') RETURNING `+transaction.ApprovalFields, id))
			if err == sql.ErrNoRows {
				return nil
			}
			if err != nil {
				return err
			}
			return transaction.AppendApprovalUpdate(cleanup, tx, a)
		})
	}()
	wait, cancel := context.WithTimeout(ctx, p.ApprovalLifetime)
	defer cancel()
	tick := time.NewTicker(150 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-wait.Done():
			return &security.Error{Purpose: "network_egress", Reason: "human_review_cancelled", Cause: wait.Err()}
		case <-tick.C:
		}
		var status string
		if err = s.Pool.QueryRowContext(wait, `SELECT status FROM active_approvals WHERE approval_id=?1`, id).Scan(&status); err != nil {
			return err
		}
		if status == "pending" {
			continue
		}
		if status != "approved" {
			return &security.Error{Purpose: "network_egress", Reason: "human_review_denied"}
		}
		return s.Write(wait, func(tx *common.Tx) error {
			// Revalidate scope, current human deny and one-shot freshness atomically.
			var live bool
			if err := tx.QueryRowContext(wait, `SELECT EXISTS(SELECT 1 FROM active_work_items WHERE session_id=?1 AND work_id=?2 AND status IN('running','queued')) AND NOT EXISTS(SELECT 1 FROM permission_sites WHERE origin=?3 AND mode='deny')`, scope.SessionID, scope.WorkID, origin).Scan(&live); err != nil {
				return err
			}
			if !live {
				return &security.Error{Purpose: "network_egress", Reason: "authority_changed"}
			}
			a, err := transaction.ScanApproval(tx.QueryRowContext(wait, `UPDATE approvals SET status='consumed',consumed_at=utc_now(),updated_at=utc_now(),revision=revision+1 WHERE approval_id=?1 AND session_id=?2 AND work_id=?3 AND action_sha256=?4 AND action_name='security.network_egress' AND decision='allow_once' AND status='approved' AND dispatch_expires_at>utc_now() RETURNING `+transaction.ApprovalFields, id, scope.SessionID, scope.WorkID, common.SHA256Bind(digest[:])))
			if err != nil {
				return &security.Error{Purpose: "network_egress", Reason: "approval_expired", Cause: err}
			}
			return transaction.AppendApprovalUpdate(wait, tx, a)
		})
	}
}
