package transaction

import (
	"context"
	"database/sql"
	"errors"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

// These routing fields belong to persisted work metadata, outside the public Work contract.
type storedSubmission struct {
	workdata.Submission
	VoiceCallID     string `json:"voiceCallId,omitempty"`
	ApprovalPurpose string `json:"approvalPurpose,omitempty"`

	BackgroundSilent      bool   `json:"backgroundSilent,omitempty"`
	InheritedSources      string `json:"inheritedSources,omitempty"`
	InheritedContext      string `json:"inheritedContext,omitempty"`
	TaskID                string `json:"delegationTaskId,omitempty"`
	PreviousRun           string `json:"previousRunId,omitempty"`
	Title                 string `json:"delegationTitle,omitempty"`
	DelegationRecipient   string `json:"delegationRecipientId,omitempty"`
	Depth                 int    `json:"delegationDepth,omitempty"`
	ConnectorContinuation string `json:"connectorContinuation,omitempty"`
	AvatarOutcome         string `json:"avatarOutcome,omitempty"`
	Continuation          bool   `json:"delegationContinuation,omitempty"`
	Role                  string `json:"delegationRole,omitempty"`
	BrowserWindow         string `json:"browserWindowId,omitempty"`
	BrowserContext        string `json:"browserContext,omitempty"`
	PublicResearch        bool   `json:"scheduledPublicResearch,omitempty"`
	OnboardingPhase       string `json:"onboardingPhase,omitempty"`
}

func LeasedDelegationWork(ctx context.Context, tx *common.Tx, work workdata.Work) (workdata.Work, string, error) {
	agent, err := AssertLease(ctx, tx, work)
	if err != nil {
		return workdata.Work{}, "", err
	}
	saved, err := ResumeWork(ctx, tx, tx.QueryRowContext(ctx, WorkSelect+" WHERE w.session_id=?1 AND w.work_id=?2", work.SessionID, work.ID))
	if err == nil {
		err = LoadCommandOrigin(ctx, tx, &saved)
	}
	return saved, agent, Missing(err)
}

const DelegationWaitPhase = "waiting_delegation"

const DelegatedChildren = `w.session_id=?1 AND w.kind='subagent'
	AND w.metadata_json->>'delegationRecipientId'=?2`

// The handoff and publication must use the same set of terminal runs.
const DelegatedResultFilter = DelegatedChildren + `
		AND w.status IN ('completed','failed','cancelled')
		AND w.created_at<=(SELECT created_at FROM active_work_items WHERE work_id=?3 AND session_id=?1)
		AND NOT EXISTS (SELECT 1 FROM active_work_items successor WHERE (successor.metadata_json->>'previousRunId'=w.work_id OR successor.parent_work_id=w.work_id)
			AND successor.session_id=w.session_id AND successor.metadata_json->>'delegationRecipientId'=?2 AND successor.created_at<=(SELECT created_at FROM active_work_items WHERE work_id=?3 AND session_id=?1))`

const UnsettledDelegatedChildren = DelegatedChildren + ` AND w.status NOT IN ('completed','failed','cancelled')`

// An immediate coordinator takes precedence over a separate root continuation.
func NotifyDelegationRecipient(ctx context.Context, tx *common.Tx, sessionID, recipientID string) error {
	woken, err := tx.ExecContext(ctx, `UPDATE work_items AS recipient SET status='queued',phase='admission',updated_at=utc_now()
		WHERE recipient.session_id=?1 AND recipient.work_id=?2 AND recipient.kind IN `+common.DelegationRecipients+`
		AND recipient.status='running' AND recipient.phase=?3 AND recipient.lease_owner_id IS NULL
		AND NOT EXISTS (SELECT 1 FROM active_work_items w WHERE `+UnsettledDelegatedChildren+`)`,
		sessionID, recipientID, DelegationWaitPhase)
	if err != nil || common.Affected(woken) != 0 {
		return err
	}
	return QueueDelegationContinuation(ctx, tx, sessionID, recipientID)
}

func CancelUnsettledDelegations(ctx context.Context, tx *common.Tx, sessionID, parentID string) error {
	rows, err := tx.QueryContext(ctx, `SELECT w.work_id FROM active_work_items w WHERE `+UnsettledDelegatedChildren+`
		ORDER BY w.created_at,w.work_id`, sessionID, parentID)
	if err != nil {
		return err
	}
	ids, err := common.CollectRows(rows, common.ScanScalar[string])
	if err != nil {
		return err
	}
	for _, id := range ids {
		if err := CancelWork(ctx, tx, id); err != nil {
			return err
		}
	}
	return nil
}

// queueDelegationContinuation runs in the same serialized write as parent or
// child terminalization. The last terminal transition makes one root turn
// eligible, without keeping a worker occupied while the children finish.
func QueueDelegationContinuation(ctx context.Context, tx *common.Tx, sessionID, parentID string) error {
	parent, err := ResumeWork(ctx, tx, tx.QueryRowContext(ctx, WorkSelect+`
		WHERE w.session_id=?1 AND w.work_id=?2 AND w.kind='chat' AND w.status='completed'
		AND COALESCE(w.metadata_json->'activityStopped','false')<>'true'
		AND EXISTS (SELECT 1 FROM active_sessions WHERE session_id=?1 AND archived_at IS NULL)`,
		sessionID, parentID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if parent.Scheduled || parent.DelegationContinuation {
		return nil
	}
	var ready bool
	if err := tx.QueryRowContext(ctx, `SELECT
		EXISTS (SELECT 1 FROM active_work_items w WHERE `+DelegatedChildren+`)
		AND NOT EXISTS (SELECT 1 FROM active_work_items w WHERE `+UnsettledDelegatedChildren+`)
		AND NOT EXISTS (SELECT 1 FROM active_work_items publication
			WHERE publication.session_id=?1 AND publication.parent_work_id=?2 AND publication.kind='chat'
			AND publication.metadata_json->'delegationContinuation'='true'
			AND publication.metadata_json->>'avatarOutcome' IS NULL
			AND publication.created_at >= (SELECT MAX(w.created_at) FROM active_work_items w WHERE `+DelegatedChildren+`))`,
		sessionID, parentID).Scan(&ready); err != nil {
		return err
	}
	if !ready {
		return nil
	}
	var continuation workdata.Work
	return Submit(ctx, tx, workdata.Submission{
		ID: recorderr.NewID(), SessionID: sessionID, Kind: workdata.KindChat, ParentID: parentID, Model: parent.Model,
		Text: "汇总已委派的任务", DelegationContinuation: true, DeviceBinding: workdata.DeviceBinding{VoiceCallID: parent.VoiceCallID},
	}, &continuation)
}
