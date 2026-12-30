package transaction

import (
	"context"
	"encoding/json"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	permissions "github.com/dearsprout/sprout/internal/security/review/permission"
	"time"
)

// Synthetic chat submissions may have a user row for display. The task
// metadata, not a role supplied by a model, identifies those submissions.
const ForegroundMessage = `NOT EXISTS (
 SELECT 1 FROM run_events r JOIN active_work_items w ON w.work_id=r.work_id
 WHERE r.event_seq=m.event_seq AND (coalesce(w.metadata_json->>'scheduled',0)
 OR coalesce(w.metadata_json->>'backgroundSilent',0) OR is_silent_work(w.kind)
 OR w.kind='subagent'))`

const approvalIdentity = `approval_id,session_id,work_id,origin,action_name,summary,category,scope_id,`
const approvalDetails = `,revision,created_at,expires_at,updated_at,
 COALESCE(decision,''),decided_at,consumed_at,dispatch_expires_at,COALESCE(title,''),COALESCE(explanation,'')`
const approvalDeadline = `CASE WHEN status='pending' THEN expires_at WHEN status='approved' THEN dispatch_expires_at END`
const ApprovalFields = approvalIdentity + "CASE WHEN (" + approvalDeadline + ")<=utc_now() THEN 'expired' ELSE status END" + approvalDetails

// Both partitions of a list use a single observation time, including the
// status projected for a row whose deadline falls between the two queries.
const ApprovalPageFields = approvalIdentity + "CASE WHEN (" + approvalDeadline + ")<=?1 THEN 'expired' ELSE status END" + approvalDetails + ",session_title,session_kind"

func ScanApproval(row common.Scanner) (permissions.Approval, error) {
	return scanApproval(row, false)
}

func ScanListedApproval(row common.Scanner) (permissions.Approval, error) {
	return scanApproval(row, true)
}

func scanApproval(row common.Scanner, listed bool) (permissions.Approval, error) {
	var a permissions.Approval
	var decided, consumed, dispatch *time.Time
	fields := []any{&a.ID, &a.SessionID, &a.WorkID, &a.Origin, &a.Action, &a.Summary, &a.Category, &a.ScopeID, &a.Status,
		&a.Revision, common.TimeInto(&a.CreatedAt), common.TimeInto(&a.ExpiresAt), common.TimeInto(&a.UpdatedAt), &a.Decision, common.NullableTimeInto(&decided), common.NullableTimeInto(&consumed), common.NullableTimeInto(&dispatch), &a.Title, &a.Explanation}
	if listed {
		fields = append(fields, &a.SessionTitle, &a.SessionKind)
	}
	err := row.Scan(fields...)
	if a.Category == permissions.Websites {
		a.ScopeID = permissions.SiteID(a.Origin)
	}
	a.CreatedAt, a.ExpiresAt, a.UpdatedAt = a.CreatedAt.UTC(), a.ExpiresAt.UTC(), a.UpdatedAt.UTC()
	a.AllowedDecisions = []string{}
	if a.Status == permissions.Pending {
		a.AllowedDecisions = permissions.Decisions(a.Category, a.Action)
	}
	if decided != nil {
		a.DecidedAt = decided.UTC()
	}
	if consumed != nil {
		a.ConsumedAt = consumed.UTC()
	}
	if dispatch != nil {
		a.DispatchExpiresAt = dispatch.UTC()
	}
	return a, err
}

func CollectApproval(row common.Scanner) (permissions.Approval, error) { return ScanApproval(row) }

// AppendApprovalEvent publishes a snapshot without initiating notification or review.
func AppendApprovalEvent(ctx context.Context, tx *common.Tx, a permissions.Approval) error {
	body, err := json.Marshal(a)
	if err != nil {
		return err
	}
	return AppendEvent(ctx, tx, a.SessionID, a.WorkID, "approval.updated", "", "", body)
}

func AppendApprovalUpdate(ctx context.Context, tx *common.Tx, a permissions.Approval) error {
	if err := AppendApprovalEvent(ctx, tx, a); err != nil {
		return err
	}
	if a.Status != permissions.Pending {
		return nil
	}
	if a.Category != permissions.Instance {
		if _, err := tx.ExecContext(ctx, `INSERT INTO approval_summaries(approval_id) VALUES(?) ON CONFLICT DO NOTHING`, a.ID); err != nil {
			return err
		}
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO web_push_deliveries(subscription_id,session_id,approval_id,expires_at)
		SELECT p.subscription_id,?1,?2,min(?3,strftime('%Y-%m-%d %H:%M:%f','now','+30 minutes') || '000000+00:00')
		FROM web_push_subscriptions p JOIN active_sessions s ON s.session_id=?1
		WHERE p.is_enabled AND s.archived_at IS NULL
		ON CONFLICT(subscription_id,approval_id) DO NOTHING`, a.SessionID, a.ID, common.TimeBind(a.ExpiresAt))
	return err
}

// An empty work and origin select all outstanding approvals for a policy reset.
func RevokeApprovals(ctx context.Context, tx *common.Tx, workID, origin string) error {
	return RevokeMatchingApprovals(ctx, tx, workID, origin, false)
}

func RevokeMatchingApprovals(ctx context.Context, tx *common.Tx, workID, origin string, superseded bool) error {
	rows, err := tx.QueryContext(ctx, `UPDATE approvals SET status=CASE
		WHEN (status='pending' AND expires_at<=utc_now()) OR (status='approved' AND dispatch_expires_at<=utc_now()) THEN 'expired'
		ELSE 'revoked' END,revision=revision+1,updated_at=utc_now(),is_superseded_by_work_input=?3
		WHERE status IN ('pending','approved') AND (?1='' OR work_id=?1) AND (?2='' OR (category='websites' AND origin=?2))
		RETURNING `+ApprovalFields, workID, origin, superseded)
	if err != nil {
		return err
	}
	updates, err := common.CollectRows(rows, CollectApproval)
	if err != nil {
		return err
	}
	for _, a := range updates {
		if err := ReleaseApproval(ctx, tx, a); err != nil {
			return err
		}
	}
	return nil
}
