package external

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"

	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/hook"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/runtime/tool"
)

// The local ID survives a wait. A remote request ID need not survive a turn.
// No grant or authorization decision is ever stored here.
type binding struct {
	ID     string
	Step   int
	Digest [32]byte
}

type native struct {
	answered map[string]bool
	running  map[string]string
}

func newNative() native { return native{answered: map[string]bool{}, running: map[string]string{}} }

func (n *native) handle(ctx context.Context, x *run, e Event) error {
	if e.RequestID == "" {
		return Other
	}
	if e.Kind == Permission {
		return n.permission(ctx, x, e)
	}
	id := n.running[e.RequestID]
	kind := "tool_finished"
	if e.Kind == ToolStarted {
		if id != "" {
			return nil
		}
		if x.cp.ToolCalls+len(x.cp.Pending) >= x.a.Budget.MaxToolCalls {
			return agent.ErrBudget
		}
		x.cp.ToolCalls++
		id = rand.Text()
		n.running[e.RequestID] = id
		kind = "tool_call_started"
	} else if id == "" {
		return Other
	} else {
		delete(n.running, e.RequestID)
	}
	ev := &agent.Event{Kind: agent.EventKind(kind), Tool: e.Operation.Name, CallID: id}
	if err := x.commit(ctx, agent.Item{Event: ev}); err != nil {
		return err
	}
	if x.sink != nil {
		if err := x.sink(*ev); err != nil {
			return &agent.StreamError{Cause: err}
		}
	}
	return nil
}
func (n *native) permission(ctx context.Context, x *run, e Event) error {
	op := e.Operation
	answer := func(d Decision) error { return x.thread.Answer(ctx, e.RequestID, d) }
	if n.answered[e.RequestID] || x.Authorize == nil || op.Name == "" {
		return answer(Deny)
	}
	n.answered[e.RequestID] = true
	if x.cp.ToolCalls+len(x.cp.Pending) >= x.a.Budget.MaxToolCalls {
		return agent.ErrBudget
	}
	if len(op.Arguments) == 0 {
		op.Arguments = json.RawMessage("{}")
	}
	if _, err := tool.DecodeArguments(string(op.Arguments), 1<<20); err != nil {
		return answer(Deny)
	}
	raw, err := json.Marshal([]any{op, x.in.Scope})
	if err != nil {
		return err
	}
	b := &binding{ID: rand.Text(), Step: x.cp.Steps, Digest: sha256.Sum256(raw)}
	// Only the identical operation inherits the waiting call's ID, once. Any
	// other request, or a repeat, gets a new ID and is authorized from scratch.
	if old := x.prior; old != nil && old.Digest == b.Digest {
		b, x.prior = old, nil
	}
	c := tool.Call{ToolCall: llm.ToolCall{ID: b.ID, Name: op.Name, Arguments: string(op.Arguments)}, Version: x.Name,
		Step: b.Step, Scope: x.in.Scope, RunID: x.in.RunID, Lease: x.in.Lease}
	a := tool.Action{Call: c, Target: op.Target, Summary: op.Summary, OriginalArguments: c.Arguments, Annotations: op.Annotations}
	// The authorizer can atomically park the job and release its lease.
	x.state.Request = b
	if err := x.commit(ctx); err != nil {
		return err
	}
	d, err := x.Authorize(x.snapshot(ctx), a)
	if err != nil {
		return err
	}
	if d.Verdict == hook.Wait && d.Ref != "" && len(d.Rewrite) == 0 {
		x.wait = &agent.Wait{Kind: "approval", Ref: d.Ref}
		return nil
	}
	x.state.Request = nil
	if err := x.commit(ctx); err != nil {
		return err
	}
	if d.Verdict == hook.Allow && len(d.Rewrite) == 0 {
		return answer(AllowOnce)
	}
	return answer(Deny)
}
