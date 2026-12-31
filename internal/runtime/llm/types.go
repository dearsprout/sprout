package llm

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/dearsprout/sprout/internal/shared/quota"
)

type Provider interface {
	Complete(ctx context.Context, req Request, sink StreamSink) (Response, error)
}
type ProviderRegistration struct {
	Models   []ModelSpec
	Provider Provider
	// The transport cannot express an explicit mode, even for a model
	// whose catalogue entry is shared with a different transport.
	DefaultThinkingOnly bool
}
type ModelSpec struct {
	Name            string
	ContextWindow   int
	MaxOutputTokens int
	Inputs          []Modality
	Thinking        []ThinkingMode
	ForceTool       bool
}
type Request struct {
	JSONMode         bool
	Temperature      *float64
	Model            string
	System           string
	Messages         []Message
	Tools            []Tool
	ToolChoice       ToolChoice
	Thinking         ThinkingMode
	MaxOutputTokens  int
	CacheBreakpoints []int
}
type ToolChoice struct {
	Mode ToolChoiceMode
	Name string
}
type Tool struct {
	Name        string
	Description string
	Parameters  json.RawMessage
	Strict      bool
}
type Message struct {
	Role  Role
	Parts []Part
}
type Part struct {
	Type       PartType
	Text       string
	Image      *Image
	ToolCall   *ToolCall
	ToolResult *ToolResult
	Signature  string
	Provider   *ProviderMeta
}
type ToolCall struct {
	ID        string
	Name      string
	Arguments string
	// Inferred names lack a matching declaration and are for diagnostics only.
	NameInferred bool `json:",omitempty"`
}
type ToolResult struct {
	CallID  string
	Content []Part
	IsError bool
}
type Image struct {
	MediaType string
	Data      []byte
	SHA256    string
	Width     int
	Height    int
}
type ProviderMeta struct {
	Provider string
	Model    string
	Data     json.RawMessage
}
type Response struct {
	Message    Message
	StopReason StopReason
	Usage      Usage
	Model      string
	RequestID  string
}
type Usage struct {
	InputTokens       int
	CachedInputTokens int
	OutputTokens      int
	ReasoningTokens   int
}
type StreamEvent struct {
	Kind   StreamEventKind
	ItemID string
	Text   string
	Name   string
}
type RouteError struct {
	Ref    string
	Reason string
}
type CapabilityError struct {
	Ref        string
	Capability string
}
type HTTPError struct {
	ResponseSummary string // Only bounded, safe provider labels, never raw response text.
	StatusCode      int
	RequestID       string
	RetryAfter      time.Duration
}
type ProviderError struct {
	Label     string
	Retryable bool
}
type ProtocolError struct {
	Kind       ProtocolErrorKind
	CallIndex  int
	StopReason StopReason
	RequestID  string
	Usage      Usage
	Cause      error
}

type Role string
type PartType string
type ToolChoiceMode string
type ThinkingMode string
type StopReason string
type StreamEventKind string
type StreamSink func(StreamEvent) error
type ProtocolErrorKind string
type Modality string

const (
	ThinkingDefault  ThinkingMode = "default"
	ThinkingEnabled  ThinkingMode = "enabled"
	ThinkingLow      ThinkingMode = "low"
	ThinkingDisabled ThinkingMode = "disabled"
)

var ErrEmptyReply = errors.New("llm: empty reply")

func (e *RouteError) Error() string        { return "llm: " + e.Reason }
func (e *CapabilityError) Error() string   { return "llm: unsupported " + e.Capability }
func (e *HTTPError) HTTPStatus() int       { return e.StatusCode }
func (e *HTTPError) Error() string         { return "llm: HTTP failure" }
func (e *ProtocolError) Error() string     { return "llm: " + string(e.Kind) }
func (e *ProviderError) Error() string     { return "llm: provider failure" }
func (e *ProtocolError) Unwrap() error     { return e.Cause }
func (e *ProtocolError) Temporary() bool   { return true }
func (e *RouteError) Temporary() bool      { return false }
func (e *CapabilityError) Temporary() bool { return false }
func (e *ProviderError) Temporary() bool   { return e.Retryable && !e.QuotaExhausted() }
func (e *HTTPError) Temporary() bool {
	return e.StatusCode == 408 || e.StatusCode == 429 && !e.QuotaExhausted() || e.StatusCode >= 500
}

func (e *HTTPError) QuotaExhausted() bool {
	return (e.StatusCode >= 400 && e.StatusCode < 500 && e.StatusCode != 408) && quota.Exhausted(e.ResponseSummary)
}

// In-band provider failures have no separate HTTP failure status.
func (e *ProviderError) QuotaExhausted() bool { return quota.Exhausted(e.Label) }
