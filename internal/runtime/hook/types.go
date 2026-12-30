package hook

import (
	"context"
	"encoding/json"
	"time"
)

type Decision struct {
	Verdict Verdict
	Reason  string
	Ref     string
	Rewrite json.RawMessage
}
type Hook struct {
	Timeout time.Duration
	Event   Event
	Match   string
	Handler Handler
}

type Event string
type Verdict string

const (
	BeforeStep   Event   = "before_step"
	Intermediate Event   = "intermediate" // Accepted assistant text before a tool batch.
	Failed       Event   = "failed"
	PreToolUse   Event   = "pre_tool_use"
	PostToolUse  Event   = "post_tool_use"
	Stop         Event   = "stop"
	Allow        Verdict = "allow"
	Deny         Verdict = "deny"
	Wait         Verdict = "wait"
	Next         Verdict = "next"
)

type Payload struct {
	Failure                   error
	Event                     Event
	Tool, RunID, CallID, Text string
	Arguments                 json.RawMessage
	Step                      int
}
type Handler func(context.Context, Payload) (Decision, error)
