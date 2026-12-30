package tool

import (
	"context"
	"encoding/json"
	"time"

	"github.com/dearsprout/sprout/internal/runtime/hook"
	"github.com/dearsprout/sprout/internal/runtime/job"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/shared/media"
)

type Annotations struct {
	ReadOnly    bool
	Destructive bool
	Idempotent  bool
	OpenWorld   bool
}
type Scope struct {
	Principal   string
	Origin      string
	ParentRunID string
	Depth       int
}

type Call struct {
	llm.ToolCall
	RunID, Version string
	Step           int
	Scope          Scope
	Lease          job.Lease
	InFlight       *Annotations
}
type Action struct {
	Call
	Target, Summary, OriginalArguments string
	Annotations                        Annotations
}
type Result struct {
	// Host-only binding retained with the durable receipt, never sent to the model.
	EvidenceDigest           string `json:",omitempty"`
	Quoted                   bool   `json:",omitempty"`
	LoadedNamespace          string
	Status                   string
	Text, WaitKind, Ref      string
	IsError, Retain, Trusted bool
	Images                   []media.ModelImage
	Effect                   string
}
type Authorizer func(context.Context, Action) (hook.Decision, error)
type Handler func(context.Context, Action) (Result, error)
type Chain struct {
	Reserve   func(context.Context, Action) error
	Hooks     []hook.Hook
	Authorize []Authorizer
	Allowed   []string
}
type Definition struct {
	llm.Tool
	Version       string
	Timeout       time.Duration
	Annotations   Annotations
	External      bool
	Visible       func(context.Context, Scope) bool
	Bind          func(json.RawMessage) (string, string, error)
	Handler       Handler
	Recover       func(context.Context, Call) (Result, bool, error)
	ArgumentLimit int // Maximum encoded input bytes, zero uses the host default.
	Limit         int
	Discovery     bool
	// DeferredNamespace identifies declarations that require a discovery receipt.
	// Advertise also covers phase changes unrelated to discovery.
	DeferredNamespace string
	// BatchSize opts in adjacent calls of this built-in to independent, receipted execution.
	BatchSize func([]llm.ToolCall) int
	Advertise func(context.Context) bool
}

// TextHandler adapts a bounded plain-text capability at declaration time.
func TextHandler(fn func(context.Context, Call) (string, error), limit int, missing, oversize error) Handler {
	return func(ctx context.Context, a Action) (Result, error) {
		if fn == nil {
			return Result{}, missing
		}
		body, err := fn(ctx, a.Call)
		if len(body) > limit {
			return Result{}, oversize
		}
		return Result{Text: body}, err
	}
}
