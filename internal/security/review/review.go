// Package review defines host-only ports for security checks.
package review

import (
	"context"
	"errors"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
	"time"
)

type Stage string

const (
	Input     Stage = "input"
	ToolCalls Stage = "tool_calls"
	Generated Stage = "generated"
	External  Stage = "external"
	Outbound  Stage = "outbound"
)

type Disposition string

const (
	Pass       Disposition = "pass"
	Block      Disposition = "block"
	Quarantine Disposition = "quarantine"
)

// Scope is populated by the authenticated host, never from tool arguments.
type Scope struct{ SessionID, WorkID, AgentID, CallID string }
type ContentInput struct{ ID, Text string }
type GeneratedInput struct {
	ID, Question, Text string
	Reasoning          bool
}
type ToolInput struct {
	Question string
	Calls    []rttool.Call
}

// ExternalSource is assigned by the host, never parsed from model or page text.
type ExternalSource string

const (
	WebSource    ExternalSource = "web_content"
	ToolSource   ExternalSource = "tool_output"
	QuotedSource ExternalSource = "quoted_content"
)

type ExternalInput struct {
	ID, User, Tool, Text string
	Source               ExternalSource
}

// OutboundInput covers the URL and headers of the actual request.
type OutboundInput struct {
	URL     string            `json:"url"`
	Headers map[string]string `json:"headers"`
}
type Request struct {
	Stage     Stage
	Scope     Scope
	Input     *ContentInput
	Tools     *ToolInput
	Generated *GeneratedInput
	External  *ExternalInput
	Outbound  *OutboundInput
}
type PolicyResult struct {
	Stage, PolicySHA256, Raw string
	Duration                 time.Duration
	CacheHit                 bool
}
type Review struct {
	Skipped        bool
	ID             string
	Stage          Stage
	Disposition    Disposition
	EvidenceSHA256 string
	Checks         []CheckResult
}
type CheckResult struct {
	CheckerID, Version string
	Disposition        Disposition
	Policies           []PolicyResult
	Duration           time.Duration
}
type Descriptor struct {
	ID, Version   string
	Stages        []Stage
	PolicyIDs     []string
	Timeout       time.Duration
	MaxInputBytes int
}

// Checker implementations are trusted server code. A checker cannot grant
// capabilities, mutate grants, or override another checker's decision.
type Checker interface {
	Describe() Descriptor
	Review(context.Context, Request) (CheckResult, error)
}
type ContentReviewer interface {
	ReviewInput(context.Context, ContentInput) (Review, error)
	ReviewToolCalls(context.Context, ToolInput) (Review, error)
	ReviewGenerated(context.Context, GeneratedInput) (Review, error)
}
type InjectionReviewer interface {
	ReviewExternal(context.Context, ExternalInput) (Review, error)
}
type EgressReviewer interface {
	ReviewOutbound(context.Context, OutboundInput) (Review, error)
}
type Reviewers interface {
	ContentReviewer
	InjectionReviewer
	EgressReviewer
}

// Policies is supplied by the product's versioned prompt catalog.
type Policies interface {
	Capture(context.Context) (context.Context, error)
	Resolve(context.Context, string) string
}
type Model interface {
	Complete(context.Context, llm.Request, llm.StreamSink) (llm.Response, error)
}

// ResultFailure contains only host-defined diagnostics, never classified text.
type ResultFailure struct {
	Stage, Field, Rule, OutputSHA256 string
	OutputBytes                      int
}

type Error struct {
	Purpose, Reason string
	Cause           error
	Detail          *ResultFailure
}

func (e *Error) Error() string {
	text := "security " + e.Purpose + ": " + e.Reason
	if e.Detail != nil {
		text += " stage=" + e.Detail.Stage + " field=" + e.Detail.Field + " rule=" + e.Detail.Rule
	}
	return text
}
func (e *Error) Unwrap() error { return e.Cause }
func IsFailure(err error) bool { var e *Error; return errors.As(err, &e) }
func RequirePass(v Review, err error) error {
	if err != nil {
		return err
	}
	if v.Disposition != Pass {
		return &Error{Purpose: string(v.Stage), Reason: "blocked"}
	}
	return nil
}

type scopeKey struct{}

func WithIdentity(ctx context.Context, s Scope) context.Context {
	return context.WithValue(ctx, scopeKey{}, s)
}
func Identity(ctx context.Context) Scope { s, _ := ctx.Value(scopeKey{}).(Scope); return s }

// Scope cache is owned by one work execution. Values are complete model outputs;
// each use still validates the result protocol.
type Cache interface {
	Get([32]byte) (string, bool)
	Put([32]byte, string)
}
type cacheKey struct{}

func WithCache(ctx context.Context, c Cache) context.Context {
	return context.WithValue(ctx, cacheKey{}, c)
}
func CacheFrom(ctx context.Context) Cache { c, _ := ctx.Value(cacheKey{}).(Cache); return c }
