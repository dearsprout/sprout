package external

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/runtime/tool"
)

const callLoaded = "tool.call"

func loadedFields() []tool.Field {
	return []tool.Field{tool.Required("name"), {Name: "arguments", Kind: "object", Required: true}}
}

// The transport may list tools during Open. Calls are admitted by the turn
// loop, the sole writer of the journal, even when handlers run in parallel.
type host struct {
	definitions atomic.Pointer[[]Definition]
	calls       chan *request
}
type request struct {
	name      string
	args      json.RawMessage
	reply     chan ToolResult
	forwarded bool
}

func (h *host) List() []Definition { return *h.definitions.Load() }
func (h *host) Call(ctx context.Context, name string, args json.RawMessage) (ToolResult, error) {
	q := &request{name: name, args: args, reply: make(chan ToolResult, 1)}
	// Unwrap before scheduling so concurrency, admission and journalling all
	// see exactly the same operation as a direct call.
	if name == callLoaded {
		fields, err := tool.DecodeArguments(string(args), len(args))
		if err == nil {
			fields, err = tool.ValidateArguments(loadedFields(), fields)
		}
		if err != nil {
			return ToolResult{Text: "请提供完整的 name 和 arguments 参数对象。", IsError: true}, nil
		}
		q.name, q.args, q.forwarded = fields.Text("name"), fields["arguments"], true
		if q.name == callLoaded {
			return ToolResult{Text: "不能通过此入口调用自身。", IsError: true}, nil
		}
	}
	select {
	case h.calls <- q:
	case <-ctx.Done():
		return ToolResult{}, ctx.Err()
	}
	select {
	case v := <-q.reply:
		return v, nil
	case <-ctx.Done():
		// A terminal reply may already be queued when the listener is revoked.
		select {
		case v := <-q.reply:
			return v, nil
		default:
			return ToolResult{}, ctx.Err()
		}
	}
}

func (x *run) toolScope() ([]string, llm.ToolChoice) {
	if f := x.finalPolicy(); x.cp.Finalizing && f != nil {
		return f.Tools, f.Choice
	}
	return x.a.Tools, x.a.Choice
}

// Bind once per permission scope. Loading a namespace changes admission only.
func (x *run) bindTools(ctx context.Context) {
	var defs []Definition
	names, choice := x.toolScope()
	if o := x.a.Output; o != nil && o.Proposal != nil {
		for _, d := range o.Proposal {
			defs = append(defs, Definition{Tool: d, Annotations: tool.Annotations{ReadOnly: true}})
		}
	} else if choice.Mode != "none" {
		base, deferred := x.executor.Registry.BaseDefinitions(x.snapshot(ctx), x.in.Scope, names)
		discovery := false
		for _, d := range base {
			discovery = discovery || x.executor.Discovery(d.Name)
			defs = append(defs, Definition{Tool: d, Annotations: x.executor.Annotations(d.Name)})
		}
		if deferred && discovery {
			entry := tool.Specification(callLoaded, loadedFields())
			entry.Description = "调用已加载的工具。name 填加载结果中的完整工具名，arguments 填该工具的参数对象。"
			defs = append(defs, Definition{Tool: entry, Annotations: tool.Annotations{Destructive: true, OpenWorld: true}})
		}
	}
	slices.SortFunc(defs, func(a, b Definition) int { return strings.Compare(a.Name, b.Name) })
	x.host.definitions.Store(&defs)
}

func (h *host) lists(name string) bool {
	return slices.ContainsFunc(h.List(), func(d Definition) bool { return d.Name == name })
}

func (x *run) outputTool(name string) bool {
	o := x.a.Output
	return o != nil && (o.Proposal != nil || o.TerminalTool != "" && o.TerminalTool == name)
}
func (x *run) independent(name string) bool {
	return x.executor.Annotations(name).ReadOnly && !x.outputTool(name) && (x.a.Output == nil || x.a.Output.SilentTool != name)
}
func (x *run) call(c llm.ToolCall) tool.Call {
	call := tool.Call{ToolCall: c, RunID: x.in.RunID, Lease: x.in.Lease, Scope: x.in.Scope, Version: x.cp.Versions[c.Name], Step: x.cp.PendingStep}
	if f := x.cp.InFlight; f != nil && f.ID == c.ID {
		call.InFlight = &f.Annotations
	}
	return call
}

func (x *run) admit(ctx context.Context, q *request) (tool.Call, error) {
	listed := q.name
	if q.forwarded {
		listed = callLoaded
	}
	ok := x.host.lists(listed)
	var namespace, correct string
	if ok && (x.a.Output == nil || x.a.Output.Proposal == nil) {
		names, _ := x.toolScope()
		ok, namespace = x.executor.Registry.Callable(x.snapshot(ctx), x.in.Scope, names, q.name)
		// Loaded names already carry their namespace. Name the tool meant by a repeated one.
		if _, rest, found := strings.Cut(q.name, "."); !ok && found {
			if known, deferred := x.executor.Registry.Callable(x.snapshot(ctx), x.in.Scope, names, rest); known || deferred != "" {
				correct = rest
			}
		}
	}
	if !ok {
		hint := "工具不可用或无权限。请仅调用当前允许的工具。"
		if correct != "" {
			hint = fmt.Sprintf("没有名为 %q 的工具。正确名称是 %q，请用它重新调用。", q.name, correct)
		} else if namespace != "" {
			hint = fmt.Sprintf("请先用 tool.load 加载命名空间 %q。", namespace)
		}
		q.reply <- ToolResult{Text: hint, IsError: true}
		return tool.Call{}, nil
	}
	if !x.outputTool(q.name) && x.cp.ToolCalls+len(x.cp.Pending) >= x.a.Budget.MaxToolCalls {
		return tool.Call{}, agent.ErrBudget
	}
	c := llm.ToolCall{ID: rand.Text(), Name: q.name, Arguments: string(q.args)}
	if x.cp.Versions == nil {
		x.cp.Versions = map[string]string{}
	}
	x.cp.Versions[c.Name] = x.executor.Version(c.Name)
	x.cp.PendingStep = x.cp.Steps
	x.state.Output = x.outputTool(c.Name)
	x.cp.Pending = append(x.cp.Pending, c)
	call := x.call(c)
	it := agent.Assistant("", call)
	if err := x.a.CheckOutput(x.snapshot(ctx), it.Message, x.cp.Attempts); err != nil {
		return tool.Call{}, err
	}
	it.Event = &agent.Event{Kind: "tool_call_started", Tool: c.Name, CallID: c.ID}
	// The driver cannot act on queued input until Steer or Prompt delivers it.
	// Journal the rejection together with the call: on restart the advanced
	// input cursor would no longer fence a separately persisted Pending.
	if len(x.state.Queue) != 0 {
		x.remove(call)
		x.state.Output = false
		receipt := agent.ResultItem(call, interruptedResult())
		if err := x.commit(ctx, it, receipt); err != nil {
			return tool.Call{}, err
		}
		return tool.Call{}, x.reply(ctx, q, receipt)
	}
	if q.forwarded {
		x.state.Forwarded = append(x.state.Forwarded, c.ID)
	}
	return call, x.commit(ctx, it)
}

func (x *run) reserve(ctx context.Context, a tool.Action) error {
	// Parallel reads have independent receipts. Fence each new dispatch
	// without replacing the head's intent or losing track of started reads.
	if x.cp.Pending[0].ID != a.ID {
		if !a.Annotations.ReadOnly {
			return agent.ErrContract
		}
		prev := x.state.Parallel
		x.state.Parallel = append(prev, a.ID)
		x.cp.CheckInput = true
		err := x.commit(ctx)
		x.cp.CheckInput = false
		if err != nil {
			x.state.Parallel = prev
		}
		return err
	}
	prev := x.cp.InFlight
	x.cp.InFlight = &agent.InFlightCall{ID: a.ID, Annotations: a.Annotations}
	if err := x.commit(ctx); err != nil {
		x.cp.InFlight = prev
		return err
	}
	return nil
}
func (x *run) chain() tool.Chain {
	return tool.Chain{Hooks: x.a.Hooks, Allowed: x.a.Tools, Authorize: x.a.Authorize}
}

func interruptedResult() tool.Result {
	return tool.Result{IsError: true, Text: "new input arrived before dispatch"}
}

func (x *run) interruptRestored(ctx context.Context) ([]agent.Item, error) {
	var receipts []agent.Item
	for _, pending := range x.cp.Pending {
		c := x.call(pending)
		v := interruptedResult()
		if !x.state.Output {
			got, found, err := x.executor.Recover(x.snapshot(ctx), c)
			if err != nil && err != tool.ErrUncertain {
				return nil, err
			}
			if found && err == nil {
				v = got
				x.cp.ToolCalls++
			} else if err == tool.ErrUncertain || c.InFlight != nil || slices.Contains(x.state.Parallel, c.ID) {
				v = tool.Result{IsError: true, Status: "unknown", Text: tool.ErrUncertain.Error()}
				x.cp.ToolCalls++
			}
		}
		receipts = append(receipts, agent.ResultItem(c, v))
	}
	x.cp.Pending, x.cp.InFlight, x.cp.ApprovalCall = nil, nil, ""
	x.state.Output, x.state.Parallel = false, nil
	return receipts, nil
}

// Replay only if there is no intervening input. Preserve the original ID,
// version and step for receipt lookup and authorization.
func (x *run) restoreTools(ctx context.Context) error {
	if fresh, err := x.poll(ctx); err != nil || fresh {
		return err
	}
	for len(x.cp.Pending) > 0 {
		call := x.call(x.cp.Pending[0])
		if x.state.Output {
			if !x.outputTool(call.Name) {
				return agent.ErrContract
			}
			return x.submission(ctx, call, nil)
		}
		result, interrupted, err := x.executeTool(x.snapshot(ctx), call, x.reserve)
		if interrupted {
			if fresh, pollErr := x.poll(ctx); pollErr != nil || fresh {
				return pollErr
			}
		}
		if err != nil {
			return err
		}
		if err := x.record(ctx, call, result, nil); err != nil || x.wait != nil {
			return err
		}
	}
	return nil
}

func (x *run) remove(c tool.Call) {
	if f := x.cp.InFlight; f != nil && f.ID == c.ID {
		x.cp.InFlight = nil
	}
	x.cp.Pending = slices.DeleteFunc(x.cp.Pending, func(p llm.ToolCall) bool { return p.ID == c.ID })
	x.state.Parallel = slices.DeleteFunc(x.state.Parallel, func(id string) bool { return id == c.ID })
}

func (x *run) record(ctx context.Context, c tool.Call, v tool.Result, q *request) error {
	if v.WaitKind != "" {
		x.wait = &agent.Wait{Kind: v.WaitKind, Ref: v.Ref}
		if v.WaitKind == "approval" {
			// The authority may have released the lease. Admission is durable.
			// Interrupt before releasing the call. Otherwise a driver may
			// infer another step from a provisional result during parking.
			x.parked = q
			// Leased runs persist the call ID in the parking transaction.
			// Unleased runs own their journal throughout the wait.
			if x.in.Lease.JobID == "" {
				x.cp.ApprovalCall = c.ID
				return x.commit(ctx)
			}
			return nil
		}
		x.cp.ApprovalCall = ""
		v.Text = v.Ref
	}
	x.remove(c)
	x.cp.ToolCalls++
	return x.receipt(ctx, c, v, q)
}

func (x *run) receipt(ctx context.Context, c tool.Call, v tool.Result, q *request) error {
	it := agent.ResultItem(c, v)
	batch := []agent.Item{it}
	silent := x.wait == nil && agent.SilentFinish(x.a.Output, c.Name, it)
	if silent {
		batch = append(batch, x.final(agent.Text("assistant", ""), 1))
	} else if q == nil || x.wait != nil {
		x.state.Queue = append(x.state.Queue, x.cp.ItemSeq+1)
	} else if q.forwarded {
		x.state.Forwarded = slices.DeleteFunc(x.state.Forwarded, func(id string) bool { return id == c.ID })
	}
	if err := x.commit(ctx, batch...); err != nil {
		if !silent || !errors.Is(err, agent.ErrInput) {
			return err
		}
		// The handler already finished. Only the silent completion was fenced.
		x.cp.Completed, x.cp.FinalSeq, x.cp.Inference.Active = false, 0, q != nil
		if q == nil {
			x.state.Queue = append(x.state.Queue, x.cp.ItemSeq+1)
		}
		if err := x.commit(ctx, it); err != nil {
			return err
		}
		if err := x.acceptInput(ctx, err); err != nil {
			return err
		}
	}
	if q == nil {
		return nil
	}
	return x.reply(ctx, q, it)
}

func (x *run) reply(ctx context.Context, q *request, it agent.Item) error {
	input, err := x.prepare(ctx, []agent.Item{it})
	if err != nil {
		return err
	}
	if len(input.Messages) == 0 || len(input.Messages[0].Parts) == 0 || input.Messages[0].Parts[0].ToolResult == nil {
		return agent.ErrContract
	}
	m := input.Messages[0]
	out := ToolResult{Text: m.Text(), IsError: m.Parts[0].ToolResult.IsError}
	for _, notice := range input.Messages[1:] {
		out.Text += "\n" + notice.Text()
	}
	for _, part := range m.Parts[0].ToolResult.Content {
		if part.Image != nil {
			out.Images = append(out.Images, *part.Image)
		}
	}
	q.reply <- out
	return nil
}

type reservation struct {
	action tool.Action
	reply  chan error
}
type finished struct {
	request     *request
	call        tool.Call
	result      tool.Result
	err         error
	interrupted bool
}
type workers struct {
	sync.WaitGroup
	reserves chan reservation
	results  chan finished
}

// Only a pre-tool hook or a failed reservation can supersede an action.
// An error returned by a handler or receipt writer must never be relabelled.
func (x *run) executeTool(ctx context.Context, c tool.Call, reserve func(context.Context, tool.Action) error) (tool.Result, bool, error) {
	started := c.InFlight != nil
	chain := x.chain()
	chain.Reserve = func(ctx context.Context, a tool.Action) error {
		err := reserve(ctx, a)
		if err == nil {
			started = true
		}
		return err
	}
	v, err := x.executor.Execute(ctx, c, chain)
	return v, !started && errors.Is(err, agent.ErrInput), err
}

func (w *workers) start(ctx context.Context, x *run, q *request, c tool.Call) {
	ctx = x.snapshot(ctx)
	reserve := func(ctx context.Context, a tool.Action) error {
		r := reservation{a, make(chan error, 1)}
		select {
		case w.reserves <- r:
		case <-ctx.Done():
			return ctx.Err()
		}
		select {
		case err := <-r.reply:
			return err
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	w.Go(func() {
		v, interrupted, err := x.executeTool(ctx, c, reserve)
		select {
		case w.results <- finished{q, c, v, err, interrupted}:
		case <-ctx.Done():
		}
	})
}

func (x *run) submission(ctx context.Context, c tool.Call, q *request) error {
	x.remove(c)
	x.state.Output = false
	it := agent.Assistant("", c)
	v, err := agent.ValidateOutput(x.snapshot(ctx), x.a.Output, it)
	if err != nil {
		return x.interruptSubmission(ctx, c, q, err)
	}
	if v.Hint != "" || v.Finalize {
		if err := x.correct(ctx, v, agent.ToolResult(c.ID, c.Step, "not_dispatched", v.Hint)); err != nil {
			return err
		}
		if q != nil {
			q.reply <- ToolResult{Text: v.Hint, IsError: true}
		}
		return nil
	}
	if x.a.Output.TerminalTool == c.Name {
		it = agent.ToolResult(c.ID, c.Step, "completed", string(v.Structured))
	} else {
		// Complete the already journalled proposal without creating a second call.
		it.Replaces = []int64{x.cp.ItemSeq}
	}
	it.Structured = v.Structured
	if err := x.commit(ctx, x.final(it, 0)); err != nil {
		return x.interruptSubmission(ctx, c, q, err)
	}
	if q != nil {
		q.reply <- ToolResult{Text: string(v.Structured)}
	}
	return nil
}

func (x *run) interruptSubmission(ctx context.Context, c tool.Call, q *request, cause error) error {
	if !errors.Is(cause, agent.ErrInput) {
		return cause
	}
	x.cp.Completed, x.cp.FinalSeq, x.cp.Inference.Active = false, 0, q != nil
	if err := x.receipt(ctx, c, interruptedResult(), q); err != nil {
		return err
	}
	return x.acceptInput(ctx, cause)
}

var errActiveCalls = errors.New("turn ended with active tools")
