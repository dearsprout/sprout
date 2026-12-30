// Package permission defines Sprout's policy and human approval contracts.
package permission

import "github.com/dearsprout/sprout/internal/shared/dom"

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"github.com/dearsprout/sprout/internal/shared/network"

	"time"
)

type Category string

const (
	Connectors Category = "connectors"
	Websites   Category = "websites"
	Apps       Category = "apps"
	Tasks      Category = "tasks"
	Network    Category = "network"
	Exec       Category = "exec"
	Instance   Category = "instance" // Per-call instance actions. Never a reusable grant.
)

func (c Category) Valid() bool {
	switch c {
	case Connectors, Websites, Apps, Tasks, Network, Exec:
		return true
	default:
		return false
	}
}

const (
	AskSensitive       = "ask_sensitive"
	AskAlways          = "ask_always"
	AskNewSites        = "ask_unfamiliar_or_sharing"
	Ask                = "ask"
	Allow              = "allow"
	Deny               = "deny"
	AllowOnce          = "allow_once"
	AllowForTask       = "allow_for_this_task"
	AllowAllWebForTask = "allow_all_web_access_for_this_task"
	AllowAlways        = "allow_always"
	Default            = "default"
)

type Level string

const (
	LevelAsk  Level = "ask"
	LevelAuto Level = "auto"
	LevelFull Level = "full"
)

func (l Level) Valid() bool {
	return l == LevelAsk || l == LevelAuto || l == LevelFull
}

// Only interactive work can set aside per-site and per-method restrictions.
// The zero level (including unattended work) keeps the saved policy.
func (l Level) IgnoresOverrides() bool {
	return l == LevelAuto || l == LevelFull
}

// A PATCH may omit level. An explicit null or empty value is invalid even
// when the request also changes a category.
func (l *Level) UnmarshalJSON(data []byte) error {
	var value string
	if json.Unmarshal(data, &value) != nil || !Level(value).Valid() {
		return errors.New("invalid approval level")
	}
	*l = Level(value)
	return nil
}

type Defaults struct {
	Level      Level  `json:"level"`
	Connectors string `json:"connectors"`
	Websites   string `json:"websites"`
}

type DefaultsChange struct {
	Level      Level  `json:"level,omitempty"`
	Revision   int64  `json:"revision"`
	Connectors string `json:"connectors,omitempty"`
	Websites   string `json:"websites,omitempty"`
}

func (c DefaultsChange) Valid() bool {
	return c.Revision > 0 && (c.Level != "" || c.Connectors != "" || c.Websites != "") &&
		(c.Level == "" || c.Level.Valid()) &&
		(c.Connectors == "" || c.Connectors == AskSensitive || c.Connectors == AskAlways) &&
		(c.Websites == "" || c.Websites == AskNewSites || c.Websites == AskAlways)
}

type Group struct {
	Category        Category `json:"category"`
	ItemCount       int      `json:"itemCount"`
	PermissionCount int      `json:"permissionCount"`
	Available       bool     `json:"available"`
	Editable        bool     `json:"editable"`
	Reason          string   `json:"reason,omitempty"`
}

type Snapshot struct {
	Revision int64    `json:"revision"`
	Defaults Defaults `json:"defaults"`
	Groups   []Group  `json:"groups"`
}

type Entry struct {
	Source            string `json:"source,omitempty"`
	DefaultRuleID     string `json:"defaultRuleId,omitempty"`
	DefaultVersion    string `json:"defaultVersion,omitempty"`
	IncludeSubdomains bool   `json:"includeSubdomains"`
	DefaultEnabled    bool   `json:"defaultEnabled"`
	UserMode          string `json:"userMode,omitempty"`
	ID                string `json:"id"`
	Title             string `json:"title"`
	Mode              string `json:"mode,omitempty"`
	Familiar          bool   `json:"familiar,omitempty"`
	PublicSearch      bool   `json:"publicSearch,omitempty"`
	AppID             string `json:"appId,omitempty"`
}

type Inventory struct {
	Group
	Revision int64   `json:"revision"`
	Entries  []Entry `json:"entries"`
}

type RuleChange struct {
	DefaultEnabled *bool  `json:"defaultEnabled,omitempty"`
	Revision       int64  `json:"revision"`
	Mode           string `json:"mode"`
}

func (c RuleChange) Valid() bool {
	return c.Revision > 0 && ((c.DefaultEnabled != nil && c.Mode == "") || (c.DefaultEnabled == nil && (c.Mode == Ask || c.Mode == Allow || c.Mode == Deny || c.Mode == Default)))
}

func (c RuleChange) ValidExec() bool {
	return c.Revision > 0 && c.DefaultEnabled == nil && (c.Mode == Ask || c.Mode == Deny)
}

func (c RuleChange) ValidPublicSearch() bool {
	return c.Valid() && c.DefaultEnabled == nil && c.Mode != Ask
}

type ApprovalStatus string

const (
	Pending  ApprovalStatus = "pending"
	Approved ApprovalStatus = "approved"
	Denied   ApprovalStatus = "denied"
	Expired  ApprovalStatus = "expired"
	Consumed ApprovalStatus = "consumed"
	Revoked  ApprovalStatus = "revoked"
)

const ApprovalLifetime = 5 * time.Minute

type Approval struct {
	SessionTitle      string         `json:"sessionTitle,omitempty"`
	SessionKind       string         `json:"sessionKind,omitempty"`
	ID                string         `json:"id"`
	SessionID         string         `json:"sessionId"`
	WorkID            string         `json:"workId"`
	Category          Category       `json:"category"`
	ScopeID           string         `json:"scopeId"`
	Origin            string         `json:"origin"`
	Action            string         `json:"action"`
	Summary           string         `json:"summary"`
	Title             string         `json:"title,omitempty"`
	Explanation       string         `json:"explanation,omitempty"`
	Status            ApprovalStatus `json:"status"`
	Revision          int64          `json:"revision"`
	CreatedAt         time.Time      `json:"createdAt"`
	ExpiresAt         time.Time      `json:"expiresAt"`
	UpdatedAt         time.Time      `json:"updatedAt"`
	AllowedDecisions  []string       `json:"allowedDecisions"`
	Decision          string         `json:"decision,omitempty"`
	DecidedAt         time.Time      `json:"decidedAt,omitzero"`
	ConsumedAt        time.Time      `json:"consumedAt,omitzero"`
	DispatchExpiresAt time.Time      `json:"dispatchExpiresAt,omitzero"`
}

type ApprovalList struct {
	Seq        int64      `json:"seq"`
	Pending    []Approval `json:"pending"`
	Recent     []Approval `json:"recent"`
	NextCursor string     `json:"nextCursor,omitempty"`
}

type Decision struct {
	SessionID string `json:"sessionId"`
	Revision  int64  `json:"revision"`
	Decision  string `json:"decision"`
}

// ApprovalFact is the host's receipt for a human decision on one action.
// It carries no request arguments, standing authority or dispatch capability.
type ApprovalFact struct {
	ID        string    `json:"approvalId"`
	Decision  string    `json:"decision"`
	DecidedAt time.Time `json:"decidedAt"`
	Action    string    `json:"action"`
}

type Preapproval struct {
	Digest  [32]byte
	Seconds int64
	Target  string
}

type Action struct {
	BackgroundDenial string                `json:"-"`
	CheckedRevision  int64                 `json:"-"` // Preflight only. A change requires fresh authorization.
	FullApproved     bool                  `json:"-"` // Set only from the committed dispatch.
	Preapproval      *Preapproval          `json:"-"`
	CardTitle        string                `json:"-"`
	AutoApproved     bool                  `json:"-"`
	Conversation     *ConversationSnapshot `json:"-"`

	Operation               string         `json:"-"`
	VoiceClarify            bool           `json:"-"`
	ExternalWrite           bool           `json:"-"`
	VoiceQuestion           *VoiceQuestion `json:"-"`
	ScreenOnly              bool           `json:"-"` // Host-bound sensitive connector method.
	VoiceCallID             string         `json:"-"` // Host-verified, scoped to this dispatch only.
	ExecReview              ExecReview     `json:"-"` // Host-derived scope and workspace description.
	ModelReviewID           string         `json:"-"` // Set by the dispatcher only for one reviewed operation.
	Approval                *ApprovalFact  `json:"-"` // Set only after authorization, never used for policy evaluation.
	ReviewRequired          bool           // Unclassified DOM operation: site grants alone cannot authorize it.
	ReviewContext           *WebsiteContext
	Targets                 []dom.PreparedTarget // Host-only per-step bindings, included in Digest.
	Arguments               string               // Host-bound exact tool arguments, covered by Digest.
	Key                     string
	Name                    string
	Summary                 string
	Origin                  string
	Category                Category
	ScopeID                 string
	ConnectorMode           string
	BackgroundConnectorRead bool `json:"-"`
	Digest                  [32]byte
	Sensitive               bool
	Navigation              bool
	UserNamedSite           bool
	WindowID                string
	WindowRevision          int64
	Observe                 bool
}

// Result is the policy decision for one bound operation. Faults return an error
// and no decision. Only the runtime hook converts AskUser to a suspension.
type Result string

const AskUser = "ask_user"

const DispatchLifetime = time.Minute

// AllowFull is an internal evaluator outcome, never a model verdict.
const AllowFull Result = "level_full"

type Authorization struct {
	FullApproved  bool
	AutoApproved  bool
	UserReply     string
	VoiceCallID   string
	ModelReviewID string
	Approval      *ApprovalFact
	Result        Result
	Reason        string
}

var ErrPolicyChanged = errors.New("permission policy changed before dispatch")

var ErrVoiceEnded = errors.New("voice call ended before dispatch")

var ErrTargetUnavailable = errors.New("browser destination or window is not available for approval")

// Origin keeps the scheme and effective host while omitting path, credentials,
// query, and fragment from persisted approval records and display strings.
func Origin(raw string) string { return network.Origin(raw) }

func SiteID(origin string) string {
	hash := sha256.Sum256([]byte(origin))
	return hex.EncodeToString(hash[:16])
}

// Decisions are derived from the action class, never supplied by a model or client.
func Decisions(category Category, action string) []string {
	if category == Websites && (action == "browser.manage_windows#navigation" || action == "browser.use_device#navigation" || action == "browser.act#navigation" || action == "browser.manage_tabs#navigation") {
		return []string{AllowOnce, AllowForTask, AllowAllWebForTask, AllowAlways, Deny}
	}
	return []string{AllowOnce, Deny}
}
func ValidDecision(value string) bool {
	switch value {
	case AllowOnce, AllowForTask, AllowAllWebForTask, AllowAlways, Deny:
		return true
	}
	return false
}

type BrowserGrant struct {
	ID        string    `json:"id"`
	SessionID string    `json:"sessionId"`
	WorkID    string    `json:"workId"`
	Origin    string    `json:"origin"`
	Scope     string    `json:"scope"`
	CreatedAt time.Time `json:"createdAt"`
}
type BrowserGrantList struct {
	Revision int64          `json:"revision"`
	Grants   []BrowserGrant `json:"grants"`
}

// ApprovalAction records the operation class separately from a grouped tool's
// callable name. Only the host can classify an action as navigation.
func ApprovalAction(a Action) string {
	if a.Category == Websites && a.Navigation && !a.Sensitive {
		return a.Name + "#navigation"
	}
	return a.Name
}

// Facts are read under the same transaction as approval consumption. An
// evaluator must be pure: it cannot call models, block, or mutate storage.
type Facts struct {
	ExecDenial             string
	VoiceCallID            string
	ExecMode               string
	PolicyRevision         int64
	DefaultRuleID          string
	Defaults               Defaults
	SiteRule               string
	WindowGrant, TaskGrant bool
	PreviouslyDenied       bool // Earlier human refusal in this task and scope, never the current key.
}

// ForTask projects a snapshot without changing the stored settings. Apply it
// before evaluating grants, deciding to review, or checking a redirect.
func (f Facts) ForTask(unattended bool) Facts {
	if unattended {
		f.Defaults.Level = ""
	}
	if f.Defaults.Level.IgnoresOverrides() {
		if f.SiteRule == Ask || f.SiteRule == Deny {
			f.SiteRule = ""
		}
		if f.Defaults.Websites == AskAlways {
			f.Defaults.Websites = AskNewSites
		}
		if f.Defaults.Connectors == AskAlways {
			f.Defaults.Connectors = AskSensitive
		}
	}
	return f
}

type Evaluator func(Facts, Action) Result

// WebsiteReview is host-bound context for ordinary website authorization.
// It never includes cookies or credentials and cannot authorize sensitive input.
type WebsiteReview struct {
	PreviouslyDenied bool   `json:"previously_denied,omitempty"`
	Conversation     []Turn `json:"conversation,omitempty"`

	Unattended  bool            `json:"-"`
	Context     *WebsiteContext `json:"context,omitempty"`
	UserRequest string          `json:"user_request"`
	Tool        string          `json:"tool"`
	Origin      string          `json:"origin"`
	Navigation  bool            `json:"navigation"`
}

type WebsiteContext struct {
	PageURL   string               `json:"page_url,omitempty"`
	PageTitle string               `json:"page_title,omitempty"`
	TargetURL string               `json:"target_url,omitempty"`
	LinkText  string               `json:"link_text,omitempty"`
	Actions   []dom.ActionEvidence `json:"actions,omitempty"`
}
type WebsiteReviewer func(context.Context, WebsiteReview) (Result, error)

type ExecReview struct {
	Operation string `json:"-"`
	Automatic bool   `json:"-"`
	Scope     string
	State     string // Host-derived ordinary action description.
}

// VoiceQuestion is a parked request for a turn, never a grant.
type VoiceQuestion struct {
	ID, CallID, Root, ActionKey, Operation, OperationKey string
	Digest                                               [32]byte
	Revision                                             int64
}
type VoiceEvidence struct {
	Root     string
	Review   UserReview
	Revision int64
	Asked    int
	Answered bool
}
type Turn struct {
	Role string `json:"role"`
	Text string `json:"text"`
}
type ConversationSnapshot struct {
	Source, Creator, Task, WatcherOutput string
	Turns                                []Turn
	Latest, Through                      int64
}

var ErrConversationChanged = errors.New("new input during authorization")

type UserReview struct {
	BackgroundSource    string `json:"background_source,omitempty"`
	BackgroundTask      string `json:"background_task,omitempty"`
	WatcherOutput       string `json:"watcher_output,omitempty"`
	PreviouslyDenied    bool   `json:"previously_denied,omitempty"`
	Operation           string `json:"operation"`
	Question            string `json:"question"`
	QuestionInterrupted bool   `json:"question_interrupted"`
	Conversation        []Turn `json:"conversation"`
}

// ExternalReviewTimeout includes launching the isolated process and any
// handshake retry. Voice and built-in review keep their configured limits.
const ExternalReviewTimeout = 30 * time.Second

type ApprovalReviewers struct {
	Voice   func(context.Context, UserReview) (Result, error)
	Website WebsiteReviewer
	User    func(context.Context, UserReview) (Result, error)
}

// Website defaults are installation policy, not a human approval receipt.
type WebsiteRule struct {
	ID                string `json:"id"`
	Origin            string `json:"origin"`
	IncludeSubdomains bool   `json:"includeSubdomains"`
}
type WebsiteCatalog struct {
	Version string        `json:"version"`
	Rules   []WebsiteRule `json:"rules"`
}

// WebsiteMatcher is a pure security policy callback, invoked inside a snapshot.
type WebsiteMatcher func(origin string, rules []WebsiteRule) string

// WatcherReview identifies the only operations that may authorize new
// script content. Starting a background process is never a tool permission.
func (a Action) WatcherReview() bool {
	return a.Category == Exec && (a.Name == "watcher.create" || a.Name == "watcher.update" || a.Name == "watcher.dry_run")
}

func (a Action) WatcherDigest(session, work, key string) [32]byte {
	raw, _ := json.Marshal([]string{session, work, key, a.Name, a.Arguments, a.Summary})
	return sha256.Sum256(raw)
}
