package transaction

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	activitydata "github.com/dearsprout/sprout/internal/features/activity/contract"
	alarmsdata "github.com/dearsprout/sprout/internal/features/alarms/contract"
	artifactsdata "github.com/dearsprout/sprout/internal/features/artifacts/contract"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	feeddata "github.com/dearsprout/sprout/internal/features/feed/contract"
	stickerdata "github.com/dearsprout/sprout/internal/features/stickers/contract"
	widgetdata "github.com/dearsprout/sprout/internal/features/widgets/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/job"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func Submit(ctx context.Context, tx *common.Tx, input workdata.Submission, item *workdata.Work) error {
	return submit(ctx, tx, input, item, nil)
}

func submit(ctx context.Context, tx *common.Tx, input workdata.Submission, item *workdata.Work, idea *chatdata.Card) error {
	policy := input.KindPolicy()
	if policy.Kind == "" || policy.Kind != input.Kind || strings.HasPrefix(input.SessionID, "mailbox:") != (input.Kind == workdata.KindMailbox) {
		return recorderr.ErrInvalid
	}
	if len(input.Attachments) != 0 && (!policy.Chat || input.Scheduled || input.ParentID != "" && input.ConnectorContinuation == "" ||
		input.DelegationContinuation || input.OnboardingPhase != "" || !artifactsdata.ValidUploadIDs(input.Attachments)) {
		return recorderr.ErrInvalid
	}
	if input.StickerID != "" && (!input.InteractiveChat() || len(input.Attachments) != 0 || input.VoiceCallID != "") {
		return recorderr.ErrInvalid
	}
	if input.GoalCategory != "" && (!policy.Chat || !input.GoalCategory.Valid()) {
		return recorderr.ErrInvalid
	}
	if input.FeedPostID != "" && (!policy.Chat || input.Scheduled || !feeddata.ValidID(input.FeedPostID)) {
		return recorderr.ErrInvalid
	}
	if r := input.ReplyTo; r != nil {
		if !policy.Chat || input.Scheduled || !chatdata.ValidMessageID(r.MessageID) {
			return recorderr.ErrInvalid
		}
		if (r.StickerID != "" || r.WidgetID != "" || r.ReplyImage != nil) && (!input.InteractiveChat() || input.VoiceCallID != "") {
			return recorderr.ErrInvalid
		}
		if r.StickerID != "" && (!stickerdata.ValidID(r.StickerID) || r.WidgetID != "" || r.ReplyImage != nil) ||
			r.WidgetID != "" && (!widgetdata.ValidID(r.WidgetID) || r.ReplyImage != nil) ||
			r.ReplyImage != nil && !r.ReplyImage.Valid() {
			return recorderr.ErrInvalid
		}
	}
	if input.GoalReference != (workdata.GoalReference{}) &&
		(!policy.Chat || input.Scheduled || !input.GoalReference.Valid()) {
		return recorderr.ErrInvalid
	}
	if input.GoalIntent != "" && !input.HasGoalSubgoalIntent() {
		return recorderr.ErrInvalid
	}
	if input.InstallationID != "" && (!policy.Chat || input.Scheduled || !alarmsdata.ValidID(input.InstallationID)) {
		return recorderr.ErrInvalid
	}
	input.InstallationID = strings.ToLower(input.InstallationID)
	existing, err := ResumeWork(ctx, tx, tx.QueryRowContext(ctx, WorkSelect+" WHERE w.work_id=?1", input.ID))
	if err == nil {
		if err := CheckSubmissionRetry(existing.Submission, input); err != nil {
			return err
		}
		*item = existing
		return nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	var taken bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM work_inputs WHERE request_id=?1)", input.ID).Scan(&taken); err != nil {
		return err
	}
	if taken {
		return recorderr.ErrConflict
	}
	var present int
	if err := tx.QueryRowContext(ctx, "SELECT 1 FROM active_sessions WHERE session_id=?1 AND archived_at IS NULL", input.SessionID).Scan(&present); err != nil {
		return Missing(err)
	}
	if input.ReplyTo != nil && input.ReplyTo.WidgetID != "" {
		var kind chatdata.SessionKind
		if err := tx.QueryRowContext(ctx, "SELECT kind FROM active_session_settings WHERE session_id=?", input.SessionID).Scan(&kind); err != nil {
			return Missing(err)
		}
		if kind != chatdata.SessionChat {
			return recorderr.ErrInvalid
		}
	}
	if input.HasGoalSubgoalIntent() {
		key := input.GoalReference
		if _, err := goalParentSource(ctx, tx, key.SessionID, key.GoalID); err != nil {
			if errors.Is(err, recorderr.ErrNotFound) {
				return chatdata.ErrGoalReferenceNotFound
			}
			return err
		}
	}
	if input.ModelRequest != nil {
		input.Model, err = input.ModelRequest.Resolve()
		if err != nil {
			return err
		}
	}
	var parentAgent *string
	rootWork := input.ID
	if input.ParentID != "" {
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(root_work_id,work_id), agent_id
			FROM active_work_items WHERE work_id=?1 AND session_id=?2`, input.ParentID, input.SessionID).Scan(&rootWork, &parentAgent); err != nil {
			return Missing(err)
		}
	}
	agentID := input.AgentID()
	agentKind := "root"
	if !policy.Chat {
		agentKind = "subagent"
	}
	if !policy.QuietEvents {
		if _, err := tx.ExecContext(ctx, `UPDATE sessions SET updated_at=?2 WHERE session_id=?1`, input.SessionID, common.TimeBind(time.Now().UTC())); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO agents(agent_id,kind,session_id,root_session_id,model_id,status,parent_agent_id)
		VALUES (?1,?2,?3,?3,?4,'ready',?5) ON CONFLICT (agent_id) DO NOTHING`, agentID, agentKind, input.SessionID, input.Model, parentAgent); err != nil {
		return err
	}
	raw, err := json.Marshal(storedSubmission{
		Submission: input, ApprovalPurpose: input.ApprovalPurpose, VoiceCallID: input.VoiceCallID, BackgroundSilent: input.BackgroundSilent, InheritedContext: input.InheritedContext, InheritedSources: input.InheritedSources, DelegationRecipient: input.DelegationRecipientID,
		ConnectorContinuation: input.ConnectorContinuation, Depth: input.DelegationDepth, Continuation: input.DelegationContinuation, AvatarOutcome: input.AvatarOutcome,
		TaskID: input.DelegationTaskID, PreviousRun: input.PreviousRunID, Title: input.DelegationTitle, Role: input.DelegationRole, BrowserWindow: input.BrowserWindowID, BrowserContext: input.BrowserContext, PublicResearch: input.ScheduledPublicResearch, OnboardingPhase: input.OnboardingPhase,
	})
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO work_items(work_id,root_work_id,parent_work_id,session_id,agent_id,kind,status,phase,metadata_json,acceptance_seq)
        VALUES (?1,?2,NULLIF(?3,''),?4,?5,?6,'queued','admission',?7,
            (SELECT COALESCE(MAX(acceptance_seq),0)+1 FROM work_items WHERE agent_id=?5))`,
		input.ID, rootWork, input.ParentID, input.SessionID, agentID, policy.Stored, string(raw)); err != nil {
		return err
	}
	var inputMessageID string
	if input.VoiceCallID == "" && policy.Chat && !input.DelegationContinuation && input.ConnectorContinuation == "" && input.OnboardingPhase == "" {
		if idea != nil {
			inputMessageID, err = AppendCardMessage(ctx, tx, input.SessionID, input.ID, chatdata.Message{Role: "user", Text: input.Text, Cards: []chatdata.Card{*idea}})
		} else {
			inputMessageID, err = appendSubmittedMessage(ctx, tx, input)
		}
		if err != nil {
			return err
		}
	}
	var activity activitydata.AssistantActivity
	if input.GoalCategory != "" {
		activity = activitydata.AssistantSettingGoal
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO work_executions(work_id,input_message_id,activity_kind,installation_id)
		VALUES (?1,NULLIF(?2,''),NULLIF(?3,''),NULLIF(?4,''))`, input.ID, inputMessageID, activity, input.InstallationID); err != nil {
		return err
	}
	if m := common.TransactionMetadata(tx); m != nil && m.Admission != nil {
		if err := BindSnapshot(ctx, tx, input.ID, m.Admission()); err != nil {
			return err
		}
	}
	if !policy.QuietEvents {
		if err := AppendEvent(ctx, tx, input.SessionID, input.ID, "work.queued", "", "", nil); err != nil {
			return err
		}
	}
	*item, err = ResumeWork(ctx, tx, tx.QueryRowContext(ctx, WorkSelect+" WHERE w.work_id=?1", input.ID))
	if err == nil {
		err = QueueActivity(ctx, tx, input.ID)
	}
	if err == nil && input.Kind == workdata.KindResearch {
		return captureResearchContext(ctx, tx, *item)
	}
	return err
}

func appendSubmittedMessage(ctx context.Context, tx *common.Tx, input workdata.Submission) (string, error) {
	attachments, err := promoteUploads(ctx, tx, input.SessionID, input.ID, input.Attachments)
	if err != nil {
		return "", err
	}
	message := chatdata.Message{Role: "user", Text: stickerdata.UserBody(input.Text, input.StickerID), Attachments: attachments}
	if input.StickerID != "" {
		ref, err := StickerReference(ctx, tx, input.StickerID)
		if err != nil {
			return "", err
		}
		message.Cards = append(message.Cards, ref)
	}
	if input.ReplyTo != nil {
		reply, err := replySnapshot(ctx, tx, input.SessionID, *input.ReplyTo)
		if err != nil {
			return "", err
		}
		message.ReplyTo = &reply
	}
	if input.GoalReference != (workdata.GoalReference{}) {
		ref, err := goalDiscussionReference(ctx, tx, input.GoalReference)
		if err != nil {
			return "", err
		}
		message.Cards = append(message.Cards, ref)
	}
	if input.FeedPostID != "" {
		return appendFeedDiscussion(ctx, tx, input, message)
	}
	if link, ok := LinkReference(input.Text); !input.Scheduled && ok {
		message.Cards = append(message.Cards, link)
	}
	if len(message.Cards) != 0 || message.ReplyTo != nil {
		return AppendCardMessage(ctx, tx, input.SessionID, input.ID, message)
	}
	if len(message.Attachments) != 0 {
		return appendMessageWithData(ctx, tx, input.SessionID, input.ID, message)
	}
	id := recorderr.NewID()
	return id, AppendEventAt(ctx, tx, input.SessionID, input.ID, "message.created", input.Text, "user", nil, id, time.Now())
}

func CheckSubmissionRetry(accepted, retry workdata.Submission) error {
	request := retry.ModelRequest
	requested, inherited := retry.Model, retry.DefaultedModel
	if request != nil {
		requested = request.Requested
		inherited = requested == ""
	}
	retry.InheritedContext = accepted.InheritedContext
	retry.InheritedSources = accepted.InheritedSources
	retry.Model = accepted.Model
	retry.DefaultedModel = false
	retry.ModelRequest = nil
	if len(retry.Attachments) == 0 {
		retry.Attachments = nil
	}
	if len(accepted.Attachments) == 0 {
		accepted.Attachments = nil
	}
	if img := retry.ReplyTo.Image(); img != nil && len(img.Points) == 0 && len(img.Times) == 0 {
		r := *retry.ReplyTo
		r.ReplyImage = &chatdata.ReplyImage{ArtifactID: img.ArtifactID}
		retry.ReplyTo = &r
	}
	if !reflect.DeepEqual(retry, accepted) {
		return recorderr.ErrConflict
	}
	if inherited || requested == accepted.Model {
		return nil
	}
	if request != nil {
		if err := request.CheckRetry(accepted.Model); err != nil {
			return err
		}
	}
	return recorderr.ErrConflict
}

const WorkSelect = `SELECT w.metadata_json, w.status, COALESCE(w.lease_owner_id,''), x.generation, x.failed_attempt_count, x.checkpoint_json,
	COALESCE(w.terminal_detail,''), COALESCE(w.terminal_reason,''), w.updated_at, COALESCE(x.installation_id,''),
	CASE WHEN x.approval_expires_at>utc_now() THEN COALESCE(x.approval_id,'') ELSE '' END,
 COALESCE((SELECT p.kind FROM active_session_settings p WHERE p.session_id=w.session_id),''),
 EXISTS(SELECT 1 FROM active_session_settings p WHERE p.session_id=w.session_id AND p.is_primary)
	FROM active_work_items w JOIN work_executions x USING(work_id)`

func ScanWork(row common.Scanner, cursor *json.RawMessage) (workdata.Work, error) {
	var w workdata.Work
	var raw []byte
	var installationID string
	if err := row.Scan(&raw, &w.State, &w.Owner, &w.Generation, &w.Failures, common.JsonInto(cursor), &w.Result, &w.Error, common.TimeInto(&w.UpdatedAt), &installationID, &w.WaitingApprovalID, &w.SessionKind, &w.PrimarySession); err != nil {
		return workdata.Work{}, err
	}
	var record storedSubmission
	if err := json.Unmarshal(raw, &record); err != nil {
		return workdata.Work{}, err
	}
	w.Submission = record.Submission
	w.VoiceCallID = record.VoiceCallID
	w.ApprovalPurpose = record.ApprovalPurpose
	w.BackgroundSilent = record.BackgroundSilent
	w.InheritedContext = record.InheritedContext
	w.InheritedSources = record.InheritedSources
	w.DelegationTaskID, w.PreviousRunID = record.TaskID, record.PreviousRun
	w.DelegationTitle = record.Title
	w.DelegationRecipientID = record.DelegationRecipient
	w.DelegationDepth = record.Depth
	w.DelegationContinuation = record.Continuation
	w.AvatarOutcome = record.AvatarOutcome
	w.ConnectorContinuation = record.ConnectorContinuation
	w.DelegationRole, w.BrowserWindowID = record.Role, record.BrowserWindow
	w.BrowserContext = record.BrowserContext
	w.ScheduledPublicResearch = record.PublicResearch
	w.OnboardingPhase = record.OnboardingPhase
	w.InstallationID = installationID
	return w, nil
}

func AssertLease(ctx context.Context, tx *common.Tx, work workdata.Work) (string, error) {
	var agent string
	err := tx.QueryRowContext(ctx, `SELECT w.agent_id FROM active_work_items w JOIN work_executions e USING(work_id)
		WHERE w.work_id=?1 AND w.lease_owner_id=?2 AND e.generation=?3
		AND w.status='running' AND e.lease_expires_at>utc_now()`, work.ID, work.Owner, work.Generation).Scan(&agent)
	if errors.Is(err, sql.ErrNoRows) {
		return "", job.ErrLease
	}
	return agent, err
}

func ProjectRun(ctx context.Context, tx *common.Tx, work workdata.Work, agent string, data runagent.Checkpoint, batch []runagent.Item) error {
	var previous, next sql.NullString
	if err := tx.QueryRowContext(ctx, `SELECT activity_kind,CASE WHEN ?2 IN ('','setting_goal','creating_file','editing_file','searching_memory','creating_image','searching_web','browsing_web','creating_video') THEN NULLIF(?2,'') ELSE activity_kind END FROM work_executions WHERE work_id=?1`, work.ID, string(tx.Rules.Activity.Current(work, data.Pending))).Scan(&previous, &next); err != nil {
		return err
	}
	phase := "execute"
	if data.Inference.Active {
		phase = "model"
	}
	if !data.Inference.Active {
		if _, err := tx.ExecContext(ctx, `UPDATE work_items SET metadata_json=json_remove(metadata_json,'$.modelOutput') WHERE work_id=?1`, work.ID); err != nil {
			return err
		}
	}
	compact, err := json.Marshal(common.WorkCursor{Version: 11, ItemSeq: data.ItemSeq, WorkInputSeq: data.Offsets["1"], ProcessResultSeq: data.Offsets["2"]})
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE work_executions SET checkpoint_json=?2,activity_kind=?3 WHERE work_id=?1`, work.ID, string(compact), next); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE work_items SET phase=?2,updated_at=?4 WHERE work_id=?1 AND kind='chat' AND (phase IS DISTINCT FROM ?2 OR ?3)`, work.ID, phase, previous != next, common.TimeBind(time.Now().UTC())); err != nil {
		return err
	}

	if err := SaveRestartCursor(ctx, tx, agent, work, compact); err != nil {
		return err
	}
	return projectToolTrace(ctx, tx, work, agent, data, batch)
}

func SaveRestartCursor(ctx context.Context, tx *common.Tx, agent string, work workdata.Work, compact json.RawMessage) error {
	now := common.TimeBind(time.Now())
	_, err := tx.ExecContext(ctx, `INSERT INTO restart_checkpoints(agent_id,kind,payload_json,created_at,updated_at,recovery_kind,work_id)
			VALUES(?1,?2,?3,?4,?4,'local_work',?5) ON CONFLICT(agent_id) DO UPDATE SET
			kind=excluded.kind,payload_json=excluded.payload_json,updated_at=excluded.updated_at,work_id=excluded.work_id`,
		agent, work.KindPolicy().Stored, string(compact), now, work.ID)
	return err
}

func Terminalize(ctx context.Context, tx *common.Tx, id, agent, status, result, failure string) error {
	if _, err := tx.ExecContext(ctx, `UPDATE process_receipts SET stop_reason=COALESCE(stop_reason,'owner_terminal'),stop_requested_at=COALESCE(stop_requested_at,utc_now()) WHERE work_id=?1 AND status='pending'`, id); err != nil {
		return err
	}

	if _, err := tx.ExecContext(ctx, `UPDATE work_items SET status=?2,phase='terminal',metadata_json=json_remove(metadata_json,'$.modelOutput'),lease_owner_id=NULL,
		terminal_detail=NULLIF(?3,''),terminal_reason=NULLIF(?4,''),terminalized_at=?5,updated_at=?5 WHERE work_id=?1`,
		id, status, result, failure, common.TimeBind(time.Now().UTC())); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE work_executions SET lease_expires_at=NULL, activity_kind=NULL,
		activity_title=NULL,activity_title_source_at=NULL,activity_title_at=NULL WHERE work_id=?1`, id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM restart_checkpoints WHERE agent_id=?1 AND work_id=?2`, agent, id); err != nil {
		return err
	}
	if err := RevokeApprovals(ctx, tx, id, ""); err != nil {
		return err
	}
	if err := finishScheduledRun(ctx, tx, id, status, result, failure); err != nil {
		return err
	}
	if err := settleIdeaBuild(ctx, tx, id, status); err != nil {
		return err
	}
	return QueueActivity(ctx, tx, id)
}
