// Package builtin implements the in-process agent engine.
package builtin

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/hook"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/runtime/tool"
	"github.com/dearsprout/sprout/internal/shared/toolresult"
)

type Deps struct {
	LLM         llm.Provider
	Models      *llm.Client
	Tools       *tool.Executor
	Log         agent.RunLog
	Inbox       agent.Inbox
	Attachments agent.AttachmentReader
}

var _ agent.Engine = (*Runner)(nil)

type Runner struct{ Deps }

func NewRunner(d Deps) *Runner { return &Runner{d} }

type execution struct {
	overhead, compactedOverhead int
	compactedSeq                int64
	r                           *Runner
	a                           *agent.Agent
	in                          agent.RunInput
	sink                        agent.EventSink
	executor                    *tool.Executor
	log                         agent.RunLog
	input                       []agent.Item
	cp                          agent.Checkpoint
	items                       []agent.Item
}

func (x *execution) context(ctx context.Context) context.Context {
	return agent.WithSnapshot(ctx, agent.Snapshot{Cursor: x.cp, Items: agent.View(x.items)})
}

func (x *execution) commit(ctx context.Context, batch ...agent.Item) error {
	agent.Sequence(&x.cp, x.in, batch)
	if err := x.log.Commit(ctx, x.in.Lease, x.in.RunID, batch, x.cp); err != nil {
		x.cp.ItemSeq -= int64(len(batch))
		return &agent.PersistenceError{Cause: err}
	}
	x.items = append(x.items, batch...)
	return nil
}
func publish(items []agent.Item, sink agent.EventSink) error {
	if sink != nil {
		for _, i := range items {
			if i.Event != nil {
				if err := sink(*i.Event); err != nil {
					return err
				}
			}
		}
	}
	return nil
}
func (r *Runner) Replay(ctx context.Context, id string, after int64, sink agent.EventSink) error {
	items, err := r.Log.Since(ctx, id, after)
	if err != nil {
		return err
	}
	return publish(items, sink)
}

func (r *Runner) Run(ctx context.Context, a *agent.Agent, in agent.RunInput, sink agent.EventSink) (agent.RunResult, error) {
	var zero agent.RunResult
	if err := a.Validate(); err != nil {
		return zero, err
	}
	if in.RunID == "" || r.LLM == nil {
		return zero, errors.New("missing run identity or model")
	}
	if r.Models != nil {
		ctx = r.Models.Pin(ctx)
	}
	x := &execution{r: r, a: a, in: in, sink: sink, log: r.Log, executor: r.Tools}
	if in.Volatile {
		local := agent.MemoryLogFrom(ctx)
		if local == nil {
			local = &agent.MemoryLog{}
		}
		x.log = local
		// Unleased work cannot access the durable executor's receipt store.
		if x.executor != nil {
			x.executor = tool.NewExecutor(x.executor.Registry, nil)
		}
	}
	if x.log == nil {
		return zero, errors.New("missing run log")
	}
	if a.Registry != nil || a.Receipts != nil {
		if x.executor == nil {
			x.executor = tool.NewExecutor(nil, nil)
		}
		x.executor = x.executor.Scoped(a.Registry, a.Receipts)
	}
	cp, items, found, err := x.log.Load(ctx, in.RunID)
	if err != nil {
		return zero, &agent.PersistenceError{Cause: err}
	}
	if found {
		if cp.Contract != a.Contract || !cp.Inference.Recovery.Valid() {
			return zero, agent.ErrContract
		}
		if cp.AgentDigest != a.Digest() {
			slog.InfoContext(ctx, "definition changed", "run_id", in.RunID)
		}
		x.cp, x.items = cp, items
		if len(items) > 0 && items[0].Static != nil {
			pinned := *a
			pinned.Prompts = items[0].Static
			x.a = &pinned
		}
		if cp.Inference.Active && !cp.Inference.Visible && sink != nil && !cp.Finalizing {
			if e := sink(agent.Event{Kind: agent.StreamReset, Step: cp.Steps + 1, RunID: in.RunID}); e != nil {
				return zero, &agent.StreamError{Cause: e}
			}
		}
		if x.cp.Model == "" {
			x.cp.Model = a.Model.Ref
			if in.Model != "" {
				x.cp.Model = in.Model
			}
		}
	} else {
		x.cp = agent.Checkpoint{Version: 1, AgentDigest: a.Digest(), Contract: a.Contract, StartedAt: time.Now(), Model: a.Model.Ref}
		if in.Model != "" {
			x.cp.Model = in.Model
		}
		init := agent.InitialItems(a, in)
		if err = x.commit(ctx, init...); err != nil {
			return zero, err
		}
	}
	if a.Budget.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, x.cp.StartedAt.Add(a.Budget.Timeout))
		defer cancel()
	}
	for {
		if e := ctx.Err(); e != nil {
			return zero, e
		}
		fresh, e := x.receive(ctx)
		if e != nil {
			return zero, e
		}
		if !fresh && errors.Is(err, agent.ErrInput) {
			return zero, err
		}
		if !x.cp.Completed && x.cp.InFlight == nil {
			d, e := hook.Dispatch(x.context(ctx), a.Hooks, hook.Payload{Event: hook.BeforeStep, RunID: in.RunID, Step: x.cp.Steps + 1})
			if e != nil {
				return zero, e
			}
			if d.Verdict == hook.Wait {
				return x.wait(&agent.Wait{Kind: d.Reason, Ref: d.Ref}), nil
			}
			if d.Verdict == hook.Deny {
				return zero, agent.ErrReview
			}
		}
		var wait *agent.Wait
		switch {
		case x.cp.Completed:
			result, e := x.result()
			if e != nil {
				return zero, e
			}
			d, e := hook.Dispatch(x.context(ctx), a.Hooks, hook.Payload{Event: hook.Stop, RunID: in.RunID, Step: x.cp.Steps, Text: result.Final[0].Text()})
			if e == nil && d.Verdict == hook.Wait {
				return x.wait(&agent.Wait{Kind: d.Reason, Ref: d.Ref}), nil
			}
			if e == nil && d.Verdict == hook.Deny {
				return zero, agent.ErrReview
			}
			if e == nil {
				return result, nil
			}
			err = &agent.PersistenceError{Cause: e}
		case len(x.cp.Pending) > 0:
			wait, err = x.tools(x.context(ctx))
		default:
			err = x.step(ctx)
		}
		if errors.Is(err, agent.ErrInput) {
			continue
		}
		if err != nil {
			if x.cp.Inference.Active && ctx.Err() == nil {
				if more, e := x.receive(ctx); e != nil {
					return zero, e
				} else if more {
					continue
				}
			}
			return zero, err
		}
		if wait != nil {
			return x.wait(wait), nil
		}
		if err = x.compact(x.context(ctx)); err != nil {
			return zero, err
		}
	}
}
func (x *execution) wait(w *agent.Wait) agent.RunResult {
	return agent.RunResult{Status: "waiting", Wait: w, Usage: x.cp.Usage}
}
func (x *execution) result() (agent.RunResult, error) {
	for _, it := range x.items {
		if it.Seq == x.cp.FinalSeq {
			return agent.RunResult{Status: "completed", Usage: x.cp.Usage, Final: []agent.Item{it}, Structured: it.Structured, Items: agent.View(x.items)}, nil
		}
	}
	return agent.RunResult{}, errors.New("missing final item")
}
func (x *execution) receive(ctx context.Context) (bool, error) {
	if x.cp.InFlight != nil {
		return false, nil
	}
	batch, err := agent.Poll(ctx, x.in, &x.cp, x.items, x.r.Inbox, x.a.Sources)
	if err != nil {
		return false, err
	}
	if len(batch) == 0 {
		return false, nil
	}
	var interrupted []agent.Item
	for _, c := range x.cp.Pending {
		interrupted = append(interrupted, agent.ToolResult(c.ID, x.cp.PendingStep, toolresult.ToolNotDispatched, "new input arrived before dispatch"))
	}
	x.cp.Pending = nil
	x.cp.LastUndispatched = ""
	x.cp.FinalSeq, x.cp.Completed, x.cp.Finalizing = 0, false, false
	x.cp.FinalAttempts, x.cp.Corrections = 0, 0
	x.cp.Inference = agent.InferenceState{}
	x.cp.StepFloor = x.cp.Steps + 1
	return true, x.commit(ctx, append(interrupted, batch...)...)
}
func (x *execution) tools(ctx context.Context) (*agent.Wait, error) {
	cp, e := &x.cp, x.executor
	if e == nil {
		return nil, errors.New("missing executor")
	}
	n := e.BatchSize(cp.Pending)
	if cp.ToolCalls+n > x.a.Budget.MaxToolCalls {
		return nil, agent.ErrBudget
	}
	// A per-call hook races sibling handlers in a parallel batch. Publish
	// once, from the committed assistant item, before launching any of them.
	if slices.ContainsFunc(x.a.Hooks, func(h hook.Hook) bool { return h.Event == hook.Intermediate }) {
		for _, it := range slices.Backward(agent.Current(ctx).Items) {
			if it.ToolRound != cp.PendingStep || it.Role != "assistant" {
				continue
			}
			if calls := it.Calls(); len(calls) > 0 && calls[0].ID == cp.Pending[0].ID && strings.TrimSpace(it.Text()) != "" {
				if _, err := hook.Dispatch(ctx, x.a.Hooks, hook.Payload{Event: hook.Intermediate, RunID: x.in.RunID, Step: cp.PendingStep, Text: it.Text()}); err != nil {
					return nil, err
				}
			}
			break
		}
	}
	calls := make([]tool.Call, n)
	for i, c := range cp.Pending[:n] {
		calls[i] = tool.Call{ToolCall: c, RunID: x.in.RunID, Scope: x.in.Scope, Lease: x.in.Lease, Step: cp.PendingStep, Version: cp.Versions[c.Name]}
		if f := cp.InFlight; f != nil && f.ID == c.ID {
			calls[i].InFlight = &f.Annotations
		}
	}
	chain := tool.Chain{Hooks: x.a.Hooks, Authorize: x.a.Authorize, Allowed: x.a.Tools}
	if n == 1 || !e.Annotations(calls[0].Name).ReadOnly {
		// Fence the entire independent prefix against new input exactly once,
		// after authorization and before any handler starts. Each dispatch still
		// has its own durable intent and receipt in the executor.
		reserve := sync.OnceValue(func() error {
			prev := cp.InFlight
			cp.InFlight = &agent.InFlightCall{ID: calls[0].ID, Annotations: e.Annotations(calls[0].Name)}
			if err := x.commit(ctx); err != nil {
				cp.InFlight = prev
				return err
			}
			return nil
		})
		chain.Reserve = func(context.Context, tool.Action) error { return reserve() }
	}
	results, err := e.Batch(ctx, calls, chain)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	cp.InFlight = nil
	var batch []agent.Item
	var wait *agent.Wait
	for i, v := range results {
		c := calls[i]
		if v.WaitKind == "approval" {
			// The authority may already have released the lease. Pending was committed before admission.
			return &agent.Wait{Kind: v.WaitKind, Ref: v.Ref}, nil
		}
		if v.WaitKind != "" {
			wait = &agent.Wait{Kind: v.WaitKind, Ref: v.Ref}
			v.Text = v.Ref
		}
		it := agent.ResultItem(c, v)
		if it.ToolOutcome == toolresult.ToolNotDispatched {
			key := rejectedCallKey(c)
			if cp.LastUndispatched == key {
				v.Text = stopRepeating(v.Text)
				it = agent.ResultItem(c, v)
				cp.ToolRepairSteps = min(2, x.a.Budget.MaxDiscovery)
			}
			cp.LastUndispatched = key
		} else {
			cp.LastUndispatched = ""
		}
		batch = append(batch, it)
		cp.Pending = cp.Pending[1:]
		cp.ToolCalls++
	}
	if wait == nil && len(cp.Pending) == 0 && len(batch) == 1 && agent.SilentFinish(x.a.Output, calls[0].Name, batch[0]) {
		cp.Completed = true
		cp.FinalSeq = cp.ItemSeq + int64(len(batch)) + 1
		final := agent.Text("assistant", "")
		final.Event = &agent.Event{Kind: "completed"}
		batch = append(batch, final)
	}
	return wait, x.commit(ctx, batch...)
}

// Compare intent across provider-generated IDs, key order and whitespace.
// Persist only the digest, never a second copy of the arguments.
func rejectedCallKey(c tool.Call) string {
	raw := c.Arguments
	if raw == "" {
		raw = "{}"
	}
	var obj map[string]json.RawMessage
	if json.Unmarshal([]byte(raw), &obj) == nil {
		canonical, _ := json.Marshal(obj)
		raw = string(canonical)
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(c.Name+"\x00"+raw)))
}

func stopRepeating(text string) string {
	const hint = "Stop repeating this identical call. It was not dispatched. Correct the request or choose another available tool for the original task."
	var payload map[string]json.RawMessage
	if json.Unmarshal([]byte(text), &payload) == nil && payload != nil {
		payload["retry_guidance"], _ = json.Marshal(hint)
		raw, _ := json.Marshal(payload)
		return string(raw)
	}
	return hint + " " + text
}
