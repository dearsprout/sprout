// Package external owns the run journal and policy for out-of-process engines.
// A driver translates a protocol. It never receives a lease or a tool executor.
package external

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"time"

	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/agent/retry"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/runtime/tool"
)

var (
	// Only a definitive "not found" warrants rebuilding from the journal.
	ErrThreadMissing    = errors.New("thread not found")
	ErrSteerUnsupported = errors.New("steering unsupported")
)

type Driver interface {
	// Open must release a failed process before returning. Only Prompt
	// submits input, so an interrupted Open can safely be repeated.
	Open(context.Context, ThreadSpec) (Thread, error)
}

type ThreadSpec struct {
	Model         string
	Thinking      llm.ThinkingMode
	System        string
	Tools         Endpoint
	ThreadID      string
	Isolated      bool
	Ephemeral     bool
	PreviousUsage llm.Usage
	stage         *string
}

// Opening records a fixed, driver-owned method name during synchronous Open.
// Never pass parameters, response data or a remote method name.
func (s ThreadSpec) Opening(method string) {
	if s.stage != nil {
		*s.stage = method
	}
}

// Prompt acknowledges submitted input without waiting for tools or permissions.
// The driver must keep pumping protocol traffic while the host is handling those requests.
// An empty Input on a resumed Thread means continue the interrupted work.
type Thread interface {
	ID() string
	Prompt(context.Context, Input) (<-chan Event, error)
	Steer(context.Context, Input) error
	Answer(context.Context, string, Decision) error
	Cancel(context.Context) error
	Close() error
}

type Input struct {
	// ResultName identifies a standalone restored receipt. Live calls return
	// directly to the transport, while mixed history uses message boundaries.
	ResultName  string
	ResultVia   string // Original transport entry for a forwarded receipt.
	Instruction string
	Messages    []llm.Message
	Schema      json.RawMessage
}

type Decision string

const (
	AllowOnce Decision = "allow_once"
	Deny      Decision = "deny"
)

type Kind string

const (
	TextDelta     Kind = "text_delta"
	MessageDone   Kind = "message_done"
	ReasoningDone Kind = "reasoning_done"
	ToolStarted   Kind = "tool_started"
	ToolFinished  Kind = "tool_finished"
	Permission    Kind = "permission"
	Usage         Kind = "usage"
	Compacted     Kind = "compacted"
	TurnDone      Kind = "turn_done"
	TurnFailed    Kind = "turn_failed"
)

// MessageDone.Text may contain the complete text instead of deltas.
// Usage is incremental. RequestID is local to the driver, never a host call ID.
type Event struct {
	Kind            Kind
	Text, RequestID string
	Operation       Operation
	Usage           llm.Usage
	Failure         Failure
	ResetsAt        int64
}

type Operation struct {
	Name, Target, Summary string
	Arguments             json.RawMessage
	Annotations           tool.Annotations
}

// Drivers return these safe labels for Open and transport errors as well.
type Failure string

const (
	NotInstalled Failure = "not_installed"
	ContextLimit Failure = "context_limit"
	Quota        Failure = retry.QuotaExhausted
	NotLoggedIn  Failure = "not_logged_in"
	Interrupted  Failure = "interrupted"
	Other        Failure = "external_error"
)

func (f Failure) Error() string        { return string(f) }
func (f Failure) Temporary() bool      { return f == Interrupted }
func (f Failure) QuotaExhausted() bool { return f == Quota }
func classify(err error) error {
	if terminal := retry.TerminalFailure(err); terminal != nil {
		return terminal
	}
	return err
}

type Endpoint struct {
	URL      string
	Token    string              `json:"-"`
	WireName func(string) string `json:"-"`
	List     func() []Definition `json:"-"`
}
type ToolServer interface {
	Open(context.Context, ToolHost) (ToolListener, error)
}
type ToolListener interface {
	Endpoint() Endpoint
	Close() error
}
type ToolHost interface {
	List() []Definition
	Call(context.Context, string, json.RawMessage) (ToolResult, error)
}
type Definition struct {
	llm.Tool
	tool.Annotations
}
type ToolResult struct {
	Text    string
	IsError bool
	Images  []llm.Image
}

type Deps struct {
	Start          func(context.Context) (func(error) error, error)
	Name           string
	Driver         Driver
	Server         ToolServer
	Tools          *tool.Executor
	Log            agent.RunLog
	Logger         *slog.Logger
	ApprovalResume string
	Inbox          agent.Inbox
	Attachments    agent.AttachmentReader
	Prepare        func(context.Context, []agent.Item) ([]agent.Item, error)
	Authorize      tool.Authorizer
}

type Runner struct{ Deps }

func NewRunner(d Deps) *Runner { return &Runner{d} }

var _ agent.Engine = (*Runner)(nil)

// Limit retains a provider's reported reset without inferring one from a 429.
type Limit struct{ ResetsAt time.Time }

func (l *Limit) QuotaReset() time.Time { return l.ResetsAt }
func (*Limit) Error() string           { return Quota.Error() }
func (*Limit) Unwrap() error           { return Quota }

func (f Failure) UserMessage() string {
	switch f {
	case NotInstalled:
		return "找不到外部运行时，请检查安装和可执行文件路径。"
	case NotLoggedIn:
		return "外部运行时尚未登录，请先登录。"
	case Quota:
		return "外部运行时额度已用尽，请在额度恢复后重试。"
	case ContextLimit:
		return "输入内容超过了模型的上下文长度。"
	case Interrupted:
		return "外部运行时连接中断，请重试。"
	}
	return "外部运行时执行失败，请检查模型和运行时配置。"
}
