package agent

import (
	"context"
	"encoding/json"
	"time"

	retry "github.com/dearsprout/sprout/internal/runtime/agent/retry"
	"github.com/dearsprout/sprout/internal/runtime/hook"
	"github.com/dearsprout/sprout/internal/runtime/job"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/runtime/prompt"
	"github.com/dearsprout/sprout/internal/runtime/tool"
	"github.com/dearsprout/sprout/internal/shared/media"
	"github.com/dearsprout/sprout/internal/shared/toolresult"
)

type RunLog interface {
	Commit(ctx context.Context, lease job.Lease, runID string, items []Item, cp Checkpoint) error

	Load(ctx context.Context, runID string) (Checkpoint, []Item, bool, error)

	Since(ctx context.Context, runID string, afterSeq int64) ([]Item, error)
}
type Inbox interface {
	Since(ctx context.Context, runID string, afterSeq int64) ([]Item, int64, error)
}
type AttachmentReader interface {
	Image(ctx context.Context, sha256 string) (llm.Image, error)
}
type Agent struct {
	ID           string
	Description  string
	Model        Model
	Prompts      []prompt.Block
	Dynamic      []prompt.Dynamic
	Fragments    map[int]Fragment
	Tools        []string
	Registry     *tool.Registry
	Choice       llm.ToolChoice
	Receipts     tool.ReceiptStore
	Resolver     MediaResolver
	Sources      []Inbox
	Contract     string
	Hooks        []hook.Hook
	Compact      []Compactor
	Authorize    []tool.Authorizer
	ReviewInput  []InputReviewer
	ReviewOutput []OutputReviewer
	Context      ContextPolicy
	Budget       Budget
	Output       *OutputSpec
}
type Model struct {
	Runtime         string `json:",omitempty"`
	ImageInput      bool   `json:",omitempty"`
	Ref             string
	Thinking        llm.ThinkingMode
	Timeout         time.Duration
	MaxOutputTokens int
}
type ContextPolicy struct {
	CompactAt  float64 `yaml:"compact_at"`
	KeepRecent int     `yaml:"keep_recent"`
}
type Budget struct {
	MaxSteps       int `yaml:"max_steps"`
	MaxToolCalls   int `yaml:"max_tool_calls"`
	MaxRetries     int `yaml:"max_retries"`
	MaxAttempts    int
	MaxDiscovery   int
	MaxCorrections int
	ReserveLast    bool
	Retries        retry.RetryPolicy
	Notices        map[retry.RetryClass]string
	Timeout        time.Duration
}
type OutputSpec struct {
	// A role may finish silently after a successful tool batch, in the same commit.
	SilentTool string
	// When set, withhold a matching final answer for one private revision.
	DuplicateText, DuplicateHint string
	Schema                       json.RawMessage
	Validate                     Validator
	TerminalTool                 string
	Proposal                     []llm.Tool
	Final                        *FinalPolicy
}
type CompactInput struct {
	Window, Estimated int
	LLM               llm.Provider
	Items             []Item
	Budget            int
	KeepRecent        int `yaml:"keep_recent"`
}
type RunInput struct {
	Thread   *ThreadInput
	Thinking llm.ThinkingMode
	Volatile bool
	RunID    string
	Lease    job.Lease
	Model    string
	Scope    Scope
	Labels   map[string]string
	History  []Item
	Input    []Item
}
type RunResult struct {
	Status     RunStatus
	Final      []Item
	Structured json.RawMessage
	Wait       *Wait
	Usage      llm.Usage
	Items      []Item
}
type Item struct {
	// Static is captured by the runner on the first item only. It is never
	// inherited as history by another run or passed to a model as data.
	Static             []prompt.Block  `json:",omitempty"`
	Guidance           []prompt.Block  `json:",omitempty"`
	LoadedNamespace    string          `json:",omitempty"`
	Effect             string          `json:",omitempty"`
	Structured         json.RawMessage `json:",omitempty"`
	PreviousID         string          `json:",omitempty"`
	Event              *Event          `json:",omitempty"`
	ID                 string
	Seq                int64
	llm.Message        `json:"Message"`
	Images             []media.ModelImage `json:",omitempty"`
	AttachmentRefs     []media.Attachment `json:",omitempty"`
	TrustedInstruction bool               `json:",omitempty"`
	QuotedData         []string           `json:",omitempty"`
	ToolRound          int                `json:",omitempty"`
	ToolOutcome        toolresult.Outcome `json:",omitempty"`
	Source             Source
	Quoted             bool
	SourceURLs         []string
	Retain             bool
	Replaces           []int64
}
type Checkpoint struct {
	SummaryAttempted                                 bool            `json:",omitempty"`
	Thread                                           *ThreadUpdate   `json:"-"`
	CheckInput                                       bool            `json:"-"` // Fence a parallel dispatch without changing the head intent.
	Runtime                                          string          `json:",omitempty"`
	Resume                                           json.RawMessage `json:",omitempty"`
	ApprovalCall                                     string          `json:",omitempty"` // Paused call ID until its receipt is acknowledged. Never a grant.
	ReconsideredAt                                   int             `json:",omitempty"`
	ToolRepairSteps                                  int             `json:",omitempty"`
	LastUndispatched                                 string          `json:",omitempty"`
	Rejection                                        string          `json:",omitempty"`
	PendingStep                                      int             `json:",omitempty"`
	FinalSeq                                         int64           `json:",omitempty"`
	Completed                                        bool
	StartedAt                                        time.Time
	Model                                            string
	Versions                                         map[string]string
	Contract                                         string
	Attempts, Corrections, DiscoverySteps, StepFloor int
	Finalizing                                       bool
	FinalAttempts                                    int
	Offsets                                          map[string]int64
	Version                                          int
	AgentDigest                                      string
	ItemSeq                                          int64
	Pending                                          []llm.ToolCall
	InFlight                                         *InFlightCall
	Inference                                        InferenceState
	Steps                                            int
	ToolCalls                                        int
	Usage                                            llm.Usage
	InboxSeq                                         int64
}
type Event struct {
	Metric    *retry.StepObservation `json:",omitempty"`
	AttemptID string                 `json:",omitempty"`
	RunID     string
	Step      int
	Attempt   int
	Seq       int64
	Kind      EventKind
	ItemID    string
	Text      string
	Tool      string
	CallID    string
	Labels    map[string]string
}

type Scope = tool.Scope
type RunStatus string
type Source string
type EventKind string
type EventSink func(Event) error
type Wait struct{ Kind, Ref string }
type InFlightCall struct {
	ID          string
	Annotations tool.Annotations
}
type InferenceState struct {
	Attempt, Retries int
	Visible, Active  bool
	Recovery         retry.RetryState
}
type Compactor func(context.Context, CompactInput) ([]Item, error)
type InputReview struct{ Items []Item }
type OutputReview struct {
	Message llm.Message
	Attempt int
}
type InputReviewer func(context.Context, InputReview) (hook.Decision, error)
type OutputReviewer func(context.Context, OutputReview) (hook.Decision, error)

// Engine executes one logical run, including any resumption from its log.
type Engine interface {
	Run(ctx context.Context, a *Agent, in RunInput, sink EventSink) (RunResult, error)
}

// Entry is supplied by the composition root. Inputs never contain executable code.
type Entry func(context.Context, *Agent, RunInput, EventSink) (RunResult, error)
type MediaResolver interface {
	Resolve(context.Context, []Item) ([]Item, error)
}
type Snapshot struct {
	Cursor Checkpoint
	Items  []Item
}
type Validator func(context.Context, Item) (Validation, error)
type Validation struct {
	Structured json.RawMessage
	Hint       string
	Finalize   bool
}
type FinalPolicy struct {
	Prompts       []prompt.Block
	Repair        []prompt.Block
	Tools         []string
	Choice        llm.ToolChoice
	Project       Projector
	Attempts      int
	RetryProvider bool // Allow transient provider retries within one final inference.
}
type Projector func(context.Context, Snapshot) ([]Item, error)
type snapshotKey struct{}

func Current(ctx context.Context) Snapshot { s, _ := ctx.Value(snapshotKey{}).(Snapshot); return s }

func WithSnapshot(ctx context.Context, snapshot Snapshot) context.Context {
	return context.WithValue(ctx, snapshotKey{}, snapshot)
}
