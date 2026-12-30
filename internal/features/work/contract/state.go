package contract

import (
	"github.com/dearsprout/sprout/internal/runtime/job"

	"encoding/json"
	"errors"
	"fmt"
	artifactsdata "github.com/dearsprout/sprout/internal/features/artifacts/contract"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	setup "github.com/dearsprout/sprout/internal/features/setup/contract"
	stickerdata "github.com/dearsprout/sprout/internal/features/stickers/contract"
	"github.com/dearsprout/sprout/internal/runtime/agent"
	"strings"
	"time"
	"unicode/utf8"
)

var (
	ErrWorkInputPending     = fmt.Errorf("work has new user input: %w", agent.ErrInput)
	ErrBrowserReported      = errors.New("browser task has already reported; read its report before continuing the window")
	ErrProcessResultPending = fmt.Errorf("work has an unread process result: %w", agent.ErrInput)
)

type WorkInput struct {
	Sticker    *stickerdata.Metadata
	AcceptedAt time.Time
	SourceURLs []string
	Sequence   int64
	Text       string
}

type GoalCategory string

func (c GoalCategory) Valid() bool {
	switch c {
	case "career", "health", "interests", "money", "productivity", "relationships", "something_else":
		return true
	default:
		return false
	}
}

// Bound by the host. Admission persists these through storedSubmission
// and the execution record, never through the public submission JSON.
type DeviceBinding struct {
	VoiceCallID    string
	InstallationID string
}

type BrowserBinding struct {
	BrowserWindowID string
	BrowserContext  string
}

type Submission struct {
	DeviceBinding  `json:"-"`
	BrowserBinding `json:"-"`

	ID            string               `json:"id"`
	SessionID     string               `json:"sessionId"`
	Kind          string               `json:"kind"`
	Text          string               `json:"text"`
	Attachments   []string             `json:"attachments,omitempty"`
	Model         string               `json:"model,omitempty"`
	ParentID      string               `json:"parentId,omitempty"`
	Scheduled     bool                 `json:"scheduled,omitempty"`
	GoalCategory  GoalCategory         `json:"goalCategory,omitempty"`
	FeedPostID    string               `json:"feedPostId,omitempty"`
	ReplyTo       *chatdata.ReplyInput `json:"replyTo,omitempty"`
	StickerID     string               `json:"stickerId,omitempty"`
	GoalReference GoalReference        `json:"goalReference,omitzero"`
	GoalIntent    GoalIntent           `json:"goalIntent,omitempty"`

	DefaultedModel bool          `json:"-"` // Use the accepted model when retrying an ID without an explicit model.
	ModelRequest   *ModelRequest `json:"-"`

	ApprovalPurpose string `json:"-"` // Host-compiled public purpose; never accepted from clients.

	BackgroundSilent       bool   `json:"-"`
	InheritedSources       string `json:"-"` // URLs observed by the parent, including isolated research handoffs.
	InheritedContext       string `json:"-"` // Host-captured transcript at dispatch; never accepted from clients.
	DelegationTaskID       string `json:"-"`
	PreviousRunID          string `json:"-"`
	DelegationTitle        string `json:"-"`
	DelegationRecipientID  string `json:"-"`
	ConnectorContinuation  string `json:"-"`
	AvatarOutcome          string `json:"-"`
	DelegationContinuation bool   `json:"-"`
	DelegationDepth        int    `json:"-"`
	DelegationRole         string `json:"-"`

	ScheduledPublicResearch bool   `json:"-"`
	OnboardingPhase         string `json:"-"`
}

const (
	DelegationAppBuilder     = "app_builder"
	DelegationBrowser        = "browser"
	DelegationPublicResearch = "public_research"
)

func (s Submission) AgentID() string {
	if s.KindPolicy().Chat {
		return "root:" + s.SessionID
	}
	return "work:" + s.ID
}

func (s Submission) AcceptsUserInput() bool {
	m := s.KindPolicy()
	return !s.Scheduled && !s.DelegationContinuation && m.Conversational && (m.Chat || s.DelegationDepth == 1)
}

// InteractiveChat includes user requests by text or voice. A call ID controls
// delivery. Live approval policy also requires a verified task and media stream.
func (s Submission) InteractiveChat() bool {
	return s.KindPolicy().Chat && !s.Scheduled && !s.BackgroundSilent && !s.DelegationContinuation &&
		s.DelegationRole == "" && s.DelegationRecipientID == "" && s.DelegationDepth == 0 && s.OnboardingPhase == ""
}

// CanCoordinate reports whether an immediate private delegate may delegate one level.
func (s Submission) CanCoordinate() bool {
	return s.Kind == KindSubagent && s.DelegationRecipientID != "" && s.DelegationDepth == 1 && s.DelegationRole == ""
}

// Resume is a lease-scoped read view. It never crosses a wire or becomes
// a serialized checkpoint. Domains are loaded separately from the run stream.
type Resume struct {
	Records map[string]json.RawMessage
	Cursor  agent.Checkpoint
	Items   []agent.Item
}

// Origin and follow-up evidence are reconstructed from durable ownership on claim.
type CommandOrigin struct {
	CommandSource  string
	CommandCreator string
}

type FollowupBinding struct {
	WatcherEvidence   json.RawMessage
	ScheduledFollowup bool
	UserScheduledTask bool
}

type VisionBinding struct {
	// A negative capability is pinned to the selected runtime too.
	BoundImageInput   *bool
	BrowserImageModel string
}

type Publication struct {
	Deliverables     []artifactsdata.Receipt
	PublishArtifacts bool
}

type Work struct {
	Submission
	job.Work[Resume]

	// Only trusted claim, routing and settlement code can supply these fields.
	CommandOrigin   `json:"-"`
	FollowupBinding `json:"-"`
	VisionBinding   `json:"-"`
	Publication     `json:"-"`
	PendingInstalls []setup.InstallWait  `json:"-"`
	Background      bool                 `json:"-"`
	PrimarySession  bool                 `json:"-"`
	SessionKind     chatdata.SessionKind `json:"-"`
}

func (w Work) ConnectorFollowup() bool {
	return w.Kind == KindResearch && w.Scheduled && w.ScheduledFollowup && !w.ScheduledPublicResearch
}

// BoundConnectorReads scopes unattended reads to calls with persisted,
// recheckable evidence. It does not grant a connector or a method.
func (w Work) BoundConnectorReads() bool {
	return w.ConnectorFollowup() || w.Kind == KindMailbox && w.Scheduled && w.BackgroundSilent
}

func (w Work) ForegroundText() bool {
	return w.ConnectorContinuation == "" && w.interactiveText()
}

func (w Work) interactiveText() bool {
	return w.InteractiveChat() && w.VoiceCallID == "" && w.AvatarOutcome == "" && !w.ScheduledPublicResearch && (w.SessionKind == chatdata.SessionChat || w.SessionKind == chatdata.SessionSideChat)
}
func (w Work) MainText() bool {
	return w.ForegroundText() && w.PrimarySession && w.SessionKind == chatdata.SessionChat
}

// TaskID stays stable when a new run takes over delivery and execution.
func (w Work) TaskID() string {
	if w.DelegationTaskID != "" {
		return w.DelegationTaskID
	}
	return w.ID
}

func (w Work) AcceptsImages(lookup func(string) bool) bool {
	if w.BoundImageInput != nil {
		return *w.BoundImageInput
	}
	return lookup != nil && lookup(w.Model)
}

func (w Work) BrowserVision() bool {
	return w.DelegationRole == DelegationBrowser && w.Model != "" && w.Model == w.BrowserImageModel
}

const MaxFollowupGuidance = 1000

func (s Settings) ValidGuidance() bool {
	return utf8.ValidString(s.Guidance) && !strings.ContainsRune(s.Guidance, 0) && utf8.RuneCountInString(s.Guidance) <= MaxFollowupGuidance
}

type Settings struct {
	Guidance  string `json:"guidance"`
	Followups bool   `json:"followups"`
	QuietFrom string `json:"quietFrom,omitempty"`
	QuietTo   string `json:"quietTo,omitempty"`
	TimeZone  string `json:"timeZone,omitempty"`
}

type Signal struct {
	ID        string     `json:"id"`
	SessionID string     `json:"sessionId"`
	Text      string     `json:"text"`
	ExpiresAt *time.Time `json:"expiresAt,omitempty"`
	Research  bool       `json:"research,omitempty"`
}

type Resource struct {
	Kind string          `json:"kind"`
	ID   string          `json:"id"`
	Data json.RawMessage `json:"data"`
}

// ScopeID identifies the isolation boundary for delegated work.
func (s Submission) ScopeID() string { return s.SessionID }

func (s Submission) InScope(id string) Submission { s.SessionID = id; return s }

type SessionFirstMessage struct {
	Session chatdata.Session `json:"session"`
	Work    Work             `json:"work"`
}

// UserDeviceWork excludes non-conversational seats, including automated
// continuations and unbound research. The write transaction rechecks ownership.
func (w Work) UserDeviceWork() bool {
	return (w.SessionKind == chatdata.SessionChat || w.SessionKind == chatdata.SessionSideChat) &&
		!w.ScheduledPublicResearch && w.AvatarOutcome == "" && (w.InteractiveChat() || w.ConnectorFollowup() && w.UserScheduledTask)
}

func (w Work) SetupText() bool {
	return w.interactiveText() && !w.Background && !w.GoalCategory.Valid() && (w.PrimarySession || w.SessionKind == chatdata.SessionSideChat) &&
		(w.ConnectorContinuation == "" || strings.HasPrefix(w.ConnectorContinuation, setup.InstallWaitPrefix))
}
