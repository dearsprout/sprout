package permissions

import (
	"context"
	"fmt"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	processdata "github.com/dearsprout/sprout/internal/features/process/contract"
	"github.com/dearsprout/sprout/internal/runtime/tool"
	permissions "github.com/dearsprout/sprout/internal/security/review/permission"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

// Store automatic authority separately from human decisions, in the same
// transaction as the exact dispatch intent. A revision change invalidates it
// even if exec is re-enabled before RegisterProcess.
func (d ApprovalDispatch) recordExecReview(ctx context.Context, tx *common.Tx, revision int64) error {
	a, cp := d.Action, d.checkpoint
	if len(cp.Pending) == 0 || a.ModelReviewID == "" && !a.ExecReview.Automatic && !a.FullApproved {
		return recorderr.ErrInvalid
	}
	call := tool.Call{ToolCall: cp.Pending[0], Step: cp.PendingStep}
	if a.WatcherReview() {
		return d.recordWatcherReview(ctx, tx, revision)
	}
	if call.Name != "process.exec" || a.Key != fmt.Sprintf("%d:%s", call.Step, call.ID) || a.Arguments != call.Arguments ||
		a.Digest != [32]byte(processdata.CallDigest(call)) || !processdata.MatchesExecReview(call, a.Summary, a.ExecReview) {
		return recorderr.ErrInvalid
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO work_records(work_id,domain,payload_json)
		VALUES(?1,'exec_review:'||?2,json_object('reviewId',?3,'callSha256',hex(?4),'policyRevision',?5,'authorizedAt',utc_now(),'voiceCallId',?6,'automatic',?7,'levelFull',?8))`,
		d.Work.ID, a.Key, a.ModelReviewID, a.Digest[:], revision, a.VoiceCallID, a.ExecReview.Automatic, a.FullApproved)
	return err
}

func (d ApprovalDispatch) recordWatcherReview(ctx context.Context, tx *common.Tx, revision int64) error {
	a, cp := d.Action, d.checkpoint
	if !d.Work.InteractiveChat() || !a.WatcherReview() || a.ExecReview.Automatic || a.ExecReview.Operation != a.Summary || a.Summary == "" ||
		len(cp.Pending) == 0 || cp.InFlight == nil || cp.InFlight.ID != cp.Pending[0].ID || cp.Pending[0].Name != a.Name || cp.Pending[0].Arguments != a.Arguments ||
		a.Key != fmt.Sprintf("%d:%s", cp.PendingStep, cp.Pending[0].ID) || a.Digest != a.WatcherDigest(d.Work.SessionID, d.Work.ID, a.Key) {
		return recorderr.ErrInvalid
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO work_records(work_id,domain,payload_json)
 VALUES(?1,'exec_review:'||?2,json_object('watcher',1,'reviewId',?3,'callSha256',hex(?4),'policyRevision',?5,'authorizedAt',utc_now(),'levelFull',?6))`, d.Work.ID, a.Key, a.ModelReviewID, a.Digest[:], revision, a.FullApproved)
	return err
}

func execInventory(ctx context.Context, tx *common.Tx, revision int64) (permissions.Inventory, error) {
	entry := permissions.Entry{ID: "exec", Title: "本机命令"}
	err := tx.QueryRowContext(ctx, "SELECT exec_mode FROM permission_policy WHERE singleton").Scan(&entry.Mode)
	group := permissions.Group{Category: permissions.Exec, Available: true, Editable: true, ItemCount: 1}
	if entry.Mode == permissions.Deny {
		group.PermissionCount = 1
	}
	return permissions.Inventory{Revision: revision, Group: group, Entries: []permissions.Entry{entry}}, err
}

func (s *PermissionsStore) SetExecPermission(ctx context.Context, change permissions.RuleChange) error {
	if !change.ValidExec() {
		return recorderr.ErrInvalid
	}
	return s.Write(ctx, func(tx *common.Tx) error {
		if err := transaction.AdvancePermissionRevision(ctx, tx, change.Revision); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "UPDATE permission_policy SET exec_mode=? WHERE singleton", change.Mode); err != nil {
			return err
		}
		if change.Mode == permissions.Deny {
			if err := revokeExec(ctx, tx); err != nil {
				return err
			}
			tx.StopWatchers("", "")
			rows, err := tx.QueryContext(ctx, `UPDATE watchers SET is_enabled=0,disabled_reason='本机命令已禁用',revision=revision+1,next_run_at=NULL
 WHERE trigger_kind='script' AND is_enabled RETURNING session_id,watcher_id`)
			if err != nil {
				return err
			}
			affected, err := common.CollectRows(rows, func(row common.Scanner) ([2]string, error) {
				var v [2]string
				err := row.Scan(&v[0], &v[1])
				return v, err
			})
			if err != nil {
				return err
			}
			for _, v := range affected {
				if err := transaction.WatcherChanged(ctx, tx, v[0], v[1]); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

// Consumed can precede RegisterProcess. Invalidate that authorization too,
// so a quick deny -> ask cannot revive an already dispatched command.
func revokeExec(ctx context.Context, tx *common.Tx) error {
	rows, err := tx.QueryContext(ctx, `UPDATE approvals AS a SET status='revoked',revision=revision+1,updated_at=utc_now()
 WHERE category='exec' AND (status IN ('pending','approved') OR (status='consumed'
 AND NOT EXISTS(SELECT 1 FROM process_receipts p WHERE p.work_id=a.work_id AND p.step_seq||':'||p.call_id=a.action_key)))
 RETURNING `+transaction.ApprovalFields)
	if err != nil {
		return err
	}
	revoked, err := common.CollectRows(rows, transaction.CollectApproval)
	if err != nil {
		return err
	}
	for _, a := range revoked {
		if err := transaction.ReleaseApproval(ctx, tx, a); err != nil {
			return err
		}
	}
	_, err = tx.ExecContext(ctx, `UPDATE process_receipts SET stop_reason='authority_revoked',stop_requested_at=utc_now()
 WHERE completion_sha256 IS NULL AND stop_reason IS NULL`)
	return err
}
