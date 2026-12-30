package permissions

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/job/progress"
	permissions "github.com/dearsprout/sprout/internal/security/review/permission"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	"github.com/dearsprout/sprout/internal/shared/telemetry"
)

type ApprovalDispatch struct {
	Work          workdata.Work
	agent         string
	Action        permissions.Action
	checkpoint    runagent.Checkpoint
	Policy        permissions.Evaluator
	matcher       permissions.WebsiteMatcher
	defaultRuleID string
}

func (s *PermissionsStore) ActiveVoiceCall(ctx context.Context, w workdata.Work) (string, error) {
	if w.Scheduled || w.BackgroundSilent || !(w.InteractiveChat() && w.VoiceCallID != "" || w.DelegationRole == workdata.DelegationBrowser) {
		return "", nil
	}
	id, err := transaction.ActiveVoiceCall(ctx, s.Pool, s.VoiceActive, w.SessionID, w.ID)
	if w.InteractiveChat() && id != w.VoiceCallID {
		return "", err
	}
	return id, err
}

func (s *PermissionsStore) PrepareAuthorizedAction(ctx context.Context, work workdata.Work, action permissions.Action, checkpoint runagent.Checkpoint, evaluate permissions.Evaluator) (permissions.Authorization, error) {
	var result permissions.Authorization
	if evaluate == nil {
		return blockedApproval("policy_unavailable"), recorderr.ErrInvalid
	}
	err := s.Write(ctx, func(tx *common.Tx) error {
		agent, err := transaction.AssertLease(ctx, tx, work)
		if err != nil {
			return err
		}
		if err := transaction.CheckNewActionWorkInput(ctx, tx, work, checkpoint); err != nil {
			return err
		}
		if action.Category == permissions.Exec && action.Name == "process.exec" {
			saved, _, err := transaction.LeasedDelegationWork(ctx, tx, work)
			if err != nil {
				return err
			}
			if !saved.CanExecuteCommand() || saved.BackgroundCommand() != work.BackgroundCommand() {
				result = blockedApproval("invalid_target")
				return nil
			}
			work = saved
		}
		if work.DelegationRole == workdata.DelegationBrowser {
			saved, err := transaction.ResumeWork(ctx, tx, tx.QueryRowContext(ctx, transaction.WorkSelect+" WHERE w.work_id=?1 AND w.session_id=?2", work.ID, work.SessionID))
			if err != nil {
				return transaction.Missing(err)
			}
			if saved.DelegationRole != workdata.DelegationBrowser {
				return recorderr.ErrInvalid
			}
		}
		if before := action.Conversation; before != nil {
			after, err := readConversation(ctx, tx, work, before.Through)
			if err != nil {
				return err
			}
			if after.Source != before.Source || after.Creator != before.Creator || after.Task != before.Task || after.WatcherOutput != before.WatcherOutput || after.Latest != before.Latest || after.Through != before.Through || !slices.Equal(before.Turns, after.Turns) {
				return permissions.ErrConversationChanged
			}
		}
		if action.VoiceCallID != "" {
			id, err := transaction.ActiveVoiceCall(ctx, tx, s.VoiceActive, work.SessionID, work.ID)
			if err != nil {
				return err
			}
			if id != action.VoiceCallID {
				return permissions.ErrVoiceEnded
			}
		}
		dispatch := ApprovalDispatch{Work: work, agent: agent, Action: action, checkpoint: checkpoint, Policy: evaluate, matcher: s.WebsiteMatcher}
		result, err = dispatch.authorize(ctx, tx)
		// Parking releases the lease. Record the interrupted call in this
		// transaction, without persisting the proposed dispatch intent.
		if err == nil && result.Result == permissions.AskUser && checkpoint.Runtime != "" && checkpoint.InFlight != nil {
			_, err = tx.ExecContext(ctx, `UPDATE run_cursors SET cursor_json=json_set(cursor_json,'$.ApprovalCall',?2)
 WHERE run_id=?1 AND EXISTS (SELECT 1 FROM json_each(cursor_json,'$.Pending') WHERE value->>'ID'=?2)`, work.ID, checkpoint.InFlight.ID)
		}
		if err == nil && action.VoiceCallID != "" {
			state := "closed"
			if action.VoiceClarify || action.VoiceQuestion != nil {
				state = "clarify"
			}
			_, err = tx.ExecContext(ctx, `UPDATE work_records SET payload_json=json_set(payload_json,'$.State',?)
 WHERE work_id=? AND domain GLOB 'voice_answer:*' AND payload_json->>'State'!='closed'`, state, work.ID)
		}
		if err == nil && action.VoiceCallID != "" && !s.VoiceActive(work.SessionID, action.VoiceCallID) {
			return permissions.ErrVoiceEnded
		}
		return err
	})
	return result, err
}

func (d ApprovalDispatch) authorize(ctx context.Context, tx *common.Tx) (permissions.Authorization, error) {
	policy, err := readPermissionPolicy(tx.QueryRowContext(ctx, permissionPolicy))
	if err != nil {
		return blockedApproval("policy_unavailable"), err
	}
	a := d.Action
	// A model verdict, question or fallback belongs to the level that selected
	// that path. Re-enter the dispatcher outside this transaction on change.
	if a.CheckedRevision != 0 && a.CheckedRevision != policy.Revision {
		return permissions.Authorization{}, permissions.ErrPolicyChanged
	}
	{
		// Also covers retries that arrive after hangup or a policy change.
		var reason string
		err := tx.QueryRowContext(ctx, `SELECT coalesce(payload_json->>'denial','consumed') FROM work_records
			WHERE work_id=? AND domain='review_used:'||?`, d.Work.ID, a.Key).Scan(&reason)
		if err == nil {
			return blockedApproval(reason), nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return permissions.Authorization{}, err
		}
	}
	facts, blocked, err := dispatchFacts(ctx, tx, d.Work, a, policy, d.matcher)
	if err != nil {
		return blockedApproval("policy_unavailable"), err
	}
	outcome, err := d.evaluate(ctx, tx, facts)
	if err != nil {
		return blockedApproval("policy_unavailable"), err
	}
	background := a.Category == permissions.Exec && d.Work.BackgroundCommand()
	if background {
		if facts.ExecDenial != "" {
			return blockedApproval(facts.ExecDenial), nil
		}
		if blocked || outcome != permissions.Allow || a.Name != "process.exec" || a.ScreenOnly || a.VoiceCallID != "" || a.FullApproved || facts.Defaults.Level == permissions.LevelAsk || (!a.ExecReview.Automatic && (a.ModelReviewID == "" || a.Conversation == nil || len(a.Conversation.Turns) == 0)) {
			reason := a.BackgroundDenial
			if reason == "" {
				reason = "background_exec_denied"
			}
			_, err := tx.ExecContext(ctx, `INSERT INTO work_records(work_id,domain,payload_json) VALUES(?,?,json_object('denial',?))`, d.Work.ID, commandDenialDomain(a), reason)
			return blockedApproval(reason), err
		}
	}
	var prior struct {
		permissions.ApprovalFact
		decided   *time.Time
		Digest    []byte
		Status    permissions.ApprovalStatus
		Live      bool
		ExpiresAt time.Time
	}
	err = tx.QueryRowContext(ctx, `SELECT approval_id,unhex(action_sha256),status,action_name,COALESCE(decision,''),decided_at,
		CASE WHEN status='approved' THEN COALESCE(dispatch_expires_at>utc_now(),false) ELSE expires_at>utc_now() END,expires_at
		FROM active_approvals WHERE work_id=?1 AND action_key=?2`, d.Work.ID, a.Key).
		Scan(&prior.ID, &prior.Digest, &prior.Status, &prior.Action, &prior.Decision, common.NullableTimeInto(&prior.decided), &prior.Live, common.TimeInto(&prior.ExpiresAt))
	if err == nil {
		var fact *permissions.ApprovalFact
		if background {
			return blockedApproval("background_exec_denied"), nil
		}
		if prior.decided != nil && prior.Decision != "" {
			prior.DecidedAt = prior.decided.UTC()
			fact = &prior.ApprovalFact
		}
		if prior.Status != permissions.Pending && prior.Status != permissions.Approved {
			return permissions.Authorization{Result: permissions.Deny, Reason: string(prior.Status), Approval: fact}, nil
		}
		if !prior.Live {
			return blockedApproval("expired"), transitionApproval(ctx, tx, prior.ID, prior.Status, permissions.Expired)
		}
		if outcome == permissions.Deny {
			return blockedApproval("policy_denied"), transitionApproval(ctx, tx, prior.ID, prior.Status, permissions.Revoked)
		}
		if !bytes.Equal(prior.Digest, a.Digest[:]) {
			if a.Category == permissions.Connectors || a.Category == permissions.Exec || a.Category == permissions.Instance {
				return blockedApproval("action_changed"), transitionApproval(ctx, tx, prior.ID, prior.Status, permissions.Revoked)
			}
			return blockedApproval("action_changed"), nil
		}
		if prior.Status == permissions.Pending {
			if d.Work.ApprovalSubject().Unattended {
				return blockedApproval("background_approval_unavailable"), transitionApproval(ctx, tx, prior.ID, prior.Status, permissions.Revoked)
			}
			return permissions.Authorization{Result: permissions.AskUser}, parkForApproval(ctx, tx, d.Work.ID, prior.ID, prior.ExpiresAt)
		}
		if err := transitionApproval(ctx, tx, prior.ID, permissions.Approved, permissions.Consumed); err != nil {
			return permissions.Authorization{}, err
		}
		if a.Category == permissions.Instance && a.Name == "permission.preapprove" {
			if fact == nil || a.Preapproval == nil || !fact.DecidedAt.Add(time.Duration(a.Preapproval.Seconds)*time.Second).After(time.Now()) {
				return blockedApproval("expired"), nil
			}
			if err := d.activatePreapproval(ctx, tx, prior.ID, policy.Revision); err != nil {
				return permissions.Authorization{}, err
			}
		}
		if a.WatcherReview() {
			if err := d.recordWatcherReview(ctx, tx, policy.Revision); err != nil {
				return blockedApproval("invalid_exec_review"), err
			}
		}
		d.defaultRuleID = "" // This dispatch consumes an explicit human receipt.
		result, err := d.proceed(ctx, tx)
		if err == nil {
			result.Approval = fact
		}
		return result, err
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return blockedApproval("policy_unavailable"), err
	}
	if outcome == permissions.Deny || blocked {
		reason := "policy_denied"
		if blocked {
			reason = "previously_denied"
		}
		if !d.Work.ApprovalSubject().Unattended {
			// A denied key stays denied across settings changes. Only a human
			// decision in approvals contributes to future review input.
			_, err := tx.ExecContext(ctx, `INSERT INTO work_records(work_id,domain,payload_json)
				VALUES(?, 'review_used:'||?,json_object('denial',?,'digest',hex(?),'policyRevision',?))`,
				d.Work.ID, a.Key, reason, a.Digest[:], policy.Revision)
			if err != nil {
				return permissions.Authorization{}, err
			}
		}
		return blockedApproval(reason), nil
	}
	if a.Category == permissions.Connectors && d.Work.MainText() && !a.ScreenOnly && !a.BackgroundConnectorRead {
		// A denial or previous refusal has already returned. An exact, unexpired
		// UI grant can supply only this call's consent, never a policy override.
		if fact, err := d.consumePreapproval(ctx, tx, policy.Revision); err != nil {
			return permissions.Authorization{}, err
		} else if fact != nil {
			result, err := d.proceed(ctx, tx)
			result.Approval = fact
			return result, err
		}
	}
	if outcome == permissions.AllowFull {
		cp := d.checkpoint
		if policy.Defaults.Level != permissions.LevelFull || d.Work.ApprovalSubject().Unattended || a.ScreenOnly ||
			a.ModelReviewID != "" || a.Digest == [32]byte{} || len(cp.Pending) == 0 ||
			a.Key != fmt.Sprintf("%d:%s", cp.PendingStep, cp.Pending[0].ID) ||
			cp.Pending[0].Name != a.Name || cp.Pending[0].Arguments != a.Arguments {
			return blockedApproval("action_changed"), nil
		}
		saved, err := transaction.ResumeWork(ctx, tx, tx.QueryRowContext(ctx, transaction.WorkSelect+" WHERE w.work_id=?1 AND w.session_id=?2", d.Work.ID, d.Work.SessionID))
		if err != nil {
			return permissions.Authorization{}, transaction.Missing(err)
		}
		if saved.ApprovalSubject().Unattended {
			return blockedApproval("background_approval_unavailable"), nil
		}
		d.Action.FullApproved = true
	}
	if outcome == permissions.Allow || outcome == permissions.AllowFull {
		if background || !d.Work.ApprovalSubject().Unattended {
			// Fence the exact call even if its next attempt uses a different source.
			source := "automatic"
			if d.Action.FullApproved {
				source = string(permissions.AllowFull)
			} else if a.ModelReviewID != "" {
				source = "model_review"
			}
			r, err := tx.ExecContext(ctx, `INSERT INTO work_records(work_id,domain,payload_json)
 VALUES(?, 'review_used:'||?,json_object('id',?,'digest',hex(?),'source',?,'policyRevision',?,'authorizedAt',utc_now()))
 ON CONFLICT DO NOTHING`, d.Work.ID, a.Key, a.ModelReviewID, a.Digest[:], source, policy.Revision)
			if err != nil {
				return permissions.Authorization{}, err
			}
			if common.Affected(r) != 1 {
				return blockedApproval("consumed"), nil
			}
		}
		if a.Category == permissions.Exec {
			if err := d.recordExecReview(ctx, tx, policy.Revision); err != nil {
				return blockedApproval("invalid_exec_review"), err
			}
		}
		result, err := d.proceed(ctx, tx)
		if err == nil && d.Action.FullApproved {
			result.Reason, result.FullApproved, result.VoiceCallID = string(permissions.AllowFull), true, a.VoiceCallID
		} else if err == nil && a.ModelReviewID != "" {
			result.Reason, result.ModelReviewID, result.VoiceCallID = "model_review", a.ModelReviewID, a.VoiceCallID
		} else if err == nil && a.Category == permissions.Exec {
			result.AutoApproved = a.ExecReview.Automatic
			if a.VoiceCallID != "" {
				result.Reason, result.VoiceCallID = "voice_rule", a.VoiceCallID
			} else {
				result.Reason = "automatic"
			}
		}
		return result, err
	}
	// Background product work must not create a human wait. Existing grants
	// and approved receipts have already been evaluated above.
	if d.Work.ApprovalSubject().Unattended {
		return blockedApproval("background_approval_unavailable"), nil
	}
	if q := a.VoiceQuestion; q != nil {
		if q.CallID == "" || q.CallID != a.VoiceCallID || q.Revision != policy.Revision || q.Digest != a.Digest || q.ActionKey != a.Key {
			return blockedApproval("action_changed"), nil
		}
		if err := transaction.StoreDomain(ctx, tx, d.Work.ID, "voice_question", q); err != nil {
			return permissions.Authorization{}, err
		}
		return permissions.Authorization{Result: permissions.AskUser}, parkForApproval(ctx, tx, d.Work.ID, "", time.Now().Add(30*time.Minute))
	}
	var title, explanation any
	if a.Category == permissions.Instance {
		title, explanation = a.CardTitle, "仅限这一次操作，请核对详情后确认。"
		if g := a.Preapproval; g != nil {
			explanation = fmt.Sprintf("限本任务执行一次，确认后 %d 秒内有效。", g.Seconds)
		}
	}
	action, scope := permissions.ApprovalAction(a), a.ScopeID
	created, err := transaction.ScanApproval(tx.QueryRowContext(ctx, `INSERT INTO approvals
		(approval_id,session_id,work_id,action_key,action_sha256,action_name,origin,summary,category,scope_id,title,explanation,expires_at)
		VALUES(?1,?2,?3,?4,?5,?6,?7,?8,?9,?10,?12,?13,(strftime('%Y-%m-%d %H:%M:%f', 'now', (+?11) || ' seconds') || '000000+00:00')) RETURNING `+transaction.ApprovalFields,
		recorderr.NewID(), d.Work.SessionID, d.Work.ID, a.Key, common.SHA256Bind(a.Digest[:]), action, a.Origin, a.Summary,
		a.Category, scope, int64(permissions.ApprovalLifetime/time.Second), title, explanation))
	if err != nil {
		return blockedApproval("policy_unavailable"), err
	}
	if err := parkForApproval(ctx, tx, d.Work.ID, created.ID, created.ExpiresAt); err != nil {
		return blockedApproval("policy_unavailable"), err
	}
	return permissions.Authorization{Result: permissions.AskUser}, transaction.AppendApprovalUpdate(ctx, tx, created)
}

func (d *ApprovalDispatch) evaluate(ctx context.Context, tx *common.Tx, f permissions.Facts) (permissions.Result, error) {
	a := d.Action
	if a.Category == permissions.Instance {
		if a.Origin != "local" || a.ScopeID != a.Name || !a.Setup() && (!d.Work.ForegroundText() || !a.ScreenOnly || a.ModelReviewID != "") || a.AutoApproved || a.FullApproved || a.VoiceCallID != "" {
			return permissions.Deny, nil
		}
		cp := d.checkpoint
		if len(cp.Pending) == 0 || cp.InFlight == nil || cp.InFlight.ID != cp.Pending[0].ID || cp.Pending[0].Name != a.Name || cp.Pending[0].Arguments != a.Arguments || a.Key != fmt.Sprintf("%d:%s", cp.PendingStep, cp.Pending[0].ID) || a.Digest != a.InstanceDigest(d.Work.SessionID, d.Work.ID, a.Key, a.Arguments) {
			return permissions.Deny, nil
		}
		if a.Setup() {
			if a.ScreenOnly || !a.Sensitive || a.Operation == "" || a.Operation != a.Summary || a.Preapproval != nil || !d.Work.SetupText() {
				return permissions.Deny, nil
			}
			outcome := d.Policy(f, a)
			if outcome == permissions.AskUser || outcome == permissions.AllowFull || outcome == permissions.Allow && a.ModelReviewID != "" && a.Conversation != nil && a.CheckedRevision == f.PolicyRevision {
				return outcome, nil
			}
			return permissions.Deny, nil
		}
		if a.Name == "permission.preapprove" || a.Name == "sprout.restart" || a.Name == "sprout.apply_update" {
			var primary bool
			if err := tx.QueryRowContext(ctx, `SELECT is_primary FROM active_session_settings WHERE session_id=?`, d.Work.SessionID).Scan(&primary); err != nil {
				return permissions.Deny, err
			}
			if !d.Work.MainText() || !primary {
				return permissions.Deny, nil
			}
		}
		return permissions.AskUser, nil
	}
	if a.Category == permissions.Exec {
		if !d.Work.CanExecuteCommand() || f.ExecMode != permissions.Ask {
			return permissions.Deny, nil
		}
		outcome := d.Policy(f, a)
		if outcome == permissions.AskUser || outcome == permissions.AllowFull || outcome == permissions.Allow && (a.ModelReviewID != "" || a.ExecReview.Automatic) {
			return outcome, nil
		}
		return permissions.Deny, nil
	}
	if a.Category == permissions.Connectors {
		return d.Policy(f, a), nil
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO permission_sites(origin,site_id) VALUES(?1,?2) ON CONFLICT DO NOTHING`,
		a.Origin, permissions.SiteID(a.Origin)); err != nil {
		return permissions.Deny, err
	}
	outcome := d.Policy(f, a)
	if outcome == permissions.Allow && f.DefaultRuleID != "" && f.SiteRule == "" && !f.TaskGrant && !a.Sensitive && !a.ReviewRequired && f.Defaults.Websites != permissions.AskAlways {
		d.defaultRuleID = f.DefaultRuleID
	}
	return outcome, nil
}

func (d ApprovalDispatch) proceed(ctx context.Context, tx *common.Tx) (permissions.Authorization, error) {
	// A voice or level-only dispatch must not outlive the call or level
	// as a reusable window grant.
	if d.Action.Category == permissions.Websites && d.Action.VoiceCallID == "" && !d.Action.FullApproved {
		_, err := tx.ExecContext(ctx, `INSERT INTO browser_grants(session_id,browser_run_id,origin,expires_at)
			VALUES(?1,?2,?3,(strftime('%Y-%m-%d %H:%M:%f', 'now', '+20 minutes') || '000000+00:00')) ON CONFLICT(session_id,browser_run_id) DO UPDATE
			SET origin=excluded.origin,expires_at=excluded.expires_at`, d.Work.SessionID, d.Action.WindowID, d.Action.Origin)
		if err != nil {
			return blockedApproval("policy_unavailable"), err
		}
	}
	reason := ""
	if d.defaultRuleID != "" {
		reason = "system_default:" + d.defaultRuleID
	}
	return permissions.Authorization{Result: permissions.Allow, Reason: reason}, transaction.CommitIntent(ctx, tx, d.Work, d.agent, d.checkpoint)
}

func blockedApproval(reason string) permissions.Authorization {
	return permissions.Authorization{Result: permissions.Deny, Reason: reason}
}

func parkForApproval(ctx context.Context, tx *common.Tx, workID, approvalID string, until time.Time) error {
	if _, err := tx.ExecContext(ctx, `UPDATE work_items SET status='queued',phase='admission',lease_owner_id=NULL,updated_at=utc_now() WHERE work_id=?1`, workID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE work_executions SET lease_expires_at=NULL,approval_id=NULLIF(?2,''),approval_expires_at=?3 WHERE work_id=?1`, workID, approvalID, common.TimeBind(until)); err != nil {
		return err
	}
	telemetry.Logger(ctx).InfoContext(ctx, "waiting for approval", "call_id", progress.CallID(ctx), "reason", "user_confirmation", "expires_at", until)
	return transaction.QueueActivity(ctx, tx, workID)
}

func transitionApproval(ctx context.Context, tx *common.Tx, id string, from, to permissions.ApprovalStatus) error {
	a, err := transaction.ScanApproval(tx.QueryRowContext(ctx, `UPDATE approvals SET status=?3,revision=revision+1,updated_at=utc_now(),
		consumed_at=CASE WHEN ?3='consumed' THEN utc_now() ELSE consumed_at END
		WHERE approval_id=?1 AND status=?2 RETURNING `+transaction.ApprovalFields, id, from, to))
	if errors.Is(err, sql.ErrNoRows) {
		return recorderr.ErrConflict
	}
	if err != nil {
		return err
	}
	return transaction.ReleaseApproval(ctx, tx, a)
}
