package external

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/agent/retry"
	"github.com/dearsprout/sprout/internal/runtime/hook"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/runtime/tool"
)

// Only journal positions, never transport credentials or copies of messages.
type resume struct {
	ThreadID     string
	Thinking     llm.ThinkingMode
	Total        llm.Usage
	Plan         *agent.ThreadInput `json:",omitempty"`
	HistoryCount int                `json:",omitempty"`
	Skip         []int64            `json:",omitempty"`
	Instructions string             `json:",omitempty"`
	Fragments    map[string]string  `json:",omitempty"`
	BaseTools    []string           `json:",omitzero"`
	Forwarded    []string           `json:",omitempty"` // Pending or queued call IDs only.
	Parallel     []string           `json:",omitempty"` // Reserved reads outside the head intent.
	Full         bool
	Output       bool
	Queue        []int64
	Request      *binding
}

type run struct {
	*Runner
	a         *agent.Agent
	in        agent.RunInput
	sink      agent.EventSink
	attemptID string
	itemID    string
	log       agent.RunLog
	executor  *tool.Executor
	cp        agent.Checkpoint
	items     []agent.Item
	state     resume
	prior     *binding
	wait      *agent.Wait
	thread    Thread
	host      host
	parked    *request
	store     agent.ThreadLog
	candidate *agent.ThreadRecord
	recovered bool
	update    *agent.ThreadUpdate
	finalMode bool
	rendered  map[string]string
}

func (x *run) snapshot(ctx context.Context) context.Context {
	cp := x.cp
	cp.Pending = slices.Clone(cp.Pending)
	cp.Offsets = maps.Clone(cp.Offsets)
	cp.Versions = maps.Clone(cp.Versions)
	return agent.WithSnapshot(ctx, agent.Snapshot{Cursor: cp, Items: agent.View(x.items)})
}

func (x *run) commit(ctx context.Context, batch ...agent.Item) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	raw, err := json.Marshal(x.state)
	if err != nil {
		return err
	}
	cp := x.cp
	cp.Resume, cp.Thread = raw, x.update
	agent.Sequence(&cp, x.in, batch)
	if err := x.log.Commit(ctx, x.in.Lease, x.in.RunID, batch, cp); err != nil {
		return &agent.PersistenceError{Cause: err}
	}
	x.cp.ItemSeq, x.cp.Resume, x.update = cp.ItemSeq, raw, nil
	x.items = append(x.items, batch...)
	return nil
}

func (x *run) load(ctx context.Context) error {
	cp, items, found, err := x.log.Load(ctx, x.in.RunID)
	if err != nil {
		return &agent.PersistenceError{Cause: err}
	}
	if found {
		if cp.Runtime != x.Name || cp.Contract != x.a.Contract || json.Unmarshal(cp.Resume, &x.state) != nil {
			return agent.ErrContract
		}
		x.cp, x.items = cp, items
		x.recovered = true
		if len(items) > 0 && items[0].Static != nil {
			pinned := *x.a
			pinned.Prompts = items[0].Static
			x.a = &pinned
		}
		return nil
	}
	x.cp = agent.Checkpoint{Runtime: x.Name, Version: 1, Contract: x.a.Contract, AgentDigest: x.a.Digest(), Model: x.a.Model.Ref, StartedAt: time.Now()}
	if x.in.Model != "" {
		x.cp.Model = x.in.Model
	}
	x.state.Full = true
	if x.in.Thread != nil {
		x.state.Plan = x.in.Thread
		x.state.HistoryCount = len(x.in.History)
	}
	x.state.Thinking = x.a.Model.Thinking
	if x.in.Thinking != "" {
		x.state.Thinking = x.in.Thinking
	}
	init := agent.InitialItems(x.a, x.in)
	if len(init) == 0 {
		init = []agent.Item{{Static: slices.Clone(x.a.Prompts)}}
	}
	return x.commit(ctx, init...)
}

func (r *Runner) Run(ctx context.Context, a *agent.Agent, in agent.RunInput, sink agent.EventSink) (result agent.RunResult, failure error) {
	if r.Start != nil {
		finish, err := r.Start(ctx)
		if err != nil {
			return result, err
		}
		defer func() { failure = finish(failure) }()
	}
	if a != nil && a.Model.Runtime != "" {
		in.Model, in.Thinking = "", ""
	}
	var zero agent.RunResult
	if a == nil || a.ID == "" || a.Model.Ref == "" ||
		a.Budget.MaxToolCalls < 0 || a.Budget.MaxAttempts < 0 || a.Budget.MaxCorrections < 0 ||
		a.Output != nil && len(a.Output.Schema) > 0 && !json.Valid(a.Output.Schema) {
		return zero, errors.New("invalid agent definition")
	}
	if in.RunID == "" || r.Name == "" || r.Name == "builtin" || r.Driver == nil || r.Server == nil {
		return zero, errors.New("missing run identity or external driver")
	}
	x := &run{Runner: r, a: a, in: in, sink: sink, log: r.Log, executor: r.Tools}
	if x.executor == nil {
		x.executor = tool.NewExecutor(tool.NewRegistry(), nil)
	}
	x.executor = x.executor.Scoped(a.Registry, a.Receipts)
	if in.Volatile {
		local := agent.MemoryLogFrom(ctx)
		if local == nil {
			local = &agent.MemoryLog{}
		}
		x.log = local
		x.executor = tool.NewExecutor(x.executor.Registry, nil)
	}
	if x.log == nil || x.executor.Registry == nil {
		return zero, errors.New("missing run log or registry")
	}
	if err := x.load(ctx); err != nil {
		return zero, err
	}
	if a.Budget.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, x.cp.StartedAt.Add(a.Budget.Timeout))
		defer cancel()
	}
	release, err := x.reserveThread(ctx)
	defer release()
	if err != nil {
		return zero, err
	}
	err = x.execute(ctx)
	if err != nil {
		return zero, classify(err)
	}
	if x.wait != nil {
		return agent.RunResult{Status: "waiting", Wait: x.wait, Usage: x.cp.Usage}, nil
	}
	if !x.cp.Completed || x.cp.FinalSeq < 1 || x.cp.FinalSeq > int64(len(x.items)) {
		return zero, errors.New("missing final item")
	}
	final := x.items[x.cp.FinalSeq-1]
	return agent.RunResult{Status: "completed", Final: []agent.Item{final}, Items: agent.View(x.items), Usage: x.cp.Usage, Structured: final.Structured}, nil
}

func (x *run) execute(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(x.cp.Pending) > 0 {
		if err := x.restoreTools(ctx); err != nil || x.wait != nil {
			return err
		}
	}
	if _, err := x.receive(ctx); err != nil {
		return err
	}
	if x.cp.Rejection != "" {
		return &agent.OutputError{Hint: x.cp.Rejection}
	}
	var service ToolListener
	defer func() {
		// Unblock outstanding requests before waiting for the driver to exit.
		if service != nil {
			_ = service.Close()
		}
		if x.thread != nil {
			_ = x.thread.Close()
		}
	}()
	for x.wait == nil {
		if err := ctx.Err(); err != nil {
			return err
		}
		if x.cp.Completed {
			err := x.stop(ctx)
			if !errors.Is(err, agent.ErrInput) {
				return err
			}
			if err := x.acceptInput(ctx, err); err != nil {
				return err
			}
			continue
		}
		if err := x.advance(); err != nil {
			return err
		}
		if service == nil || x.finalMode != x.cp.Finalizing {
			x.bindTools(ctx)
		}
		var err error
		if service == nil {
			x.host.calls = make(chan *request)
			service, err = x.Server.Open(ctx, &x.host)
			if err != nil {
				return err
			}
		}
		// Rebind when entering or leaving a restricted tool scope. A change
		// to per-turn instructions alone never requires a new process.
		if x.thread == nil || x.finalMode != x.cp.Finalizing || x.cp.Finalizing && x.state.Plan == nil {
			if x.thread != nil {
				if err = x.thread.Close(); err != nil {
					return err
				}
				x.thread = nil
			}
			if err = x.open(ctx, service); err != nil {
				return err
			}
		}
		if err = x.checkHook(ctx, hook.BeforeStep, x.cp.Steps+1, ""); err != nil || x.wait != nil {
			return err
		}
		input, err := x.promptInput(ctx)
		if err != nil {
			return err
		}
		// A schema belongs to the new turn. Steering only appends messages.
		if x.a.Output != nil {
			input.Schema = x.a.Output.Schema
		}
		if err = x.infer(ctx, service, input); err != nil || x.wait != nil {
			return err
		}
		x.prior = nil
	}
	return nil
}

// A retry may continue the same interrupted inference only before any
// visible answer, admitted tool or intervening input. Never repeat an action.
func (x *run) infer(ctx context.Context, service ToolListener, input Input) error {
	b := x.a.Budget
	limit := b.MaxRetries
	if b.Retries != nil {
		limit = b.Retries[retry.RetryProvider]
	}
	if f := x.finalPolicy(); x.cp.Finalizing && !b.ReserveLast && (f == nil || !f.RetryProvider) {
		limit = 0
	}
	step, calls := x.cp.Steps, x.cp.ToolCalls
	rebuilt := false
	prior := x.state.ThreadID != "" && x.state.Plan != nil && (len(x.state.Skip) > 0 || !x.state.Full)
	for {
		err := x.turn(ctx, input)
		rebuild := errors.Is(err, ContextLimit) && prior && !rebuilt
		if (!rebuild && !errors.Is(err, Interrupted)) || ctx.Err() != nil || x.cp.Inference.Visible || len(x.cp.Pending) != 0 ||
			x.cp.InFlight != nil || x.cp.ToolCalls != calls || len(x.state.Queue) != 0 || x.state.Request != nil || x.wait != nil ||
			!rebuild && x.cp.Inference.Retries >= limit || b.MaxAttempts > 0 && x.cp.Attempts >= b.MaxAttempts {
			return err
		}
		if err = x.thread.Close(); err != nil {
			return err
		}
		x.thread = nil
		x.cp.Steps = step
		if rebuild {
			x.resetThread()
			rebuilt = true
		} else {
			if x.state.Plan != nil && x.state.Full {
				x.resetThread()
			}
			x.cp.Inference.Retries++
			x.cp.Inference.Recovery = retry.RetryState{Used: map[retry.RetryClass]int{retry.RetryProvider: x.cp.Inference.Retries}, Last: retry.RetryProvider}
		}
		if err = x.commit(ctx); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(250 * time.Millisecond):
		}
		if err = x.open(ctx, service); err != nil {
			return err
		}
		schema := input.Schema
		input, err = x.promptInput(ctx)
		if err != nil {
			return err
		}
		input.Schema = schema
	}
}

func (x *run) open(ctx context.Context, service ToolListener) error {
	system, err := x.systemInstructions()
	if err != nil {
		return err
	}
	if x.candidate != nil {
		x.selectThread(*x.candidate)
		x.candidate = nil
	}
	digest := x.instructionID(system)
	if x.state.ThreadID != "" && x.state.Instructions != digest {
		x.resetThread()
	}
	x.state.Instructions = digest
	spec := ThreadSpec{Model: x.cp.Model, Thinking: x.state.Thinking, System: system, ThreadID: x.state.ThreadID, PreviousUsage: x.state.Total, Ephemeral: x.in.Volatile}
	if len(x.host.List()) > 0 {
		spec.Tools = service.Endpoint()
	} else {
		spec.Isolated = x.in.Volatile
	}
	thread, err := x.openThread(ctx, spec)
	if (errors.Is(err, ErrThreadMissing) || errors.Is(err, ContextLimit)) && spec.ThreadID != "" {
		spec.ThreadID = ""
		spec.PreviousUsage = llm.Usage{}
		x.resetThread()
		thread, err = x.openThread(ctx, spec)
	}
	if err != nil {
		return err
	}
	x.thread = thread
	x.state.ThreadID = thread.ID()
	x.finalMode = x.cp.Finalizing
	x.trackThread(spec.ThreadID == "", false)
	// A prior grant is eligible only during the very first resumed turn.
	x.prior, x.state.Request = x.state.Request, nil
	return x.commit(ctx)
}

func (x *run) finalPolicy() *agent.FinalPolicy {
	if x.a.Output == nil {
		return nil
	}
	return x.a.Output.Final
}

func (x *run) advance() error {
	b, f := x.a.Budget, x.finalPolicy()
	limit := x.cp.StepLimit(b)
	exhausted := limit > 0 && x.cp.Steps >= limit
	if f != nil && (exhausted || b.ReserveLast && (limit > 0 && x.cp.Steps+1 >= limit || b.MaxAttempts > 0 && x.cp.Attempts+1 >= b.MaxAttempts || b.MaxToolCalls > 0 && x.cp.ToolCalls >= b.MaxToolCalls)) {
		x.cp.Finalizing = true
	}
	if b.MaxAttempts > 0 && x.cp.Attempts >= b.MaxAttempts || exhausted && !x.cp.Finalizing {
		return agent.ErrBudget
	}
	if x.cp.Finalizing {
		if f == nil || x.cp.FinalAttempts >= f.Attempts {
			return agent.ErrBudget
		}
		x.cp.FinalAttempts++
	}
	return nil
}

func (x *run) checkHook(ctx context.Context, kind hook.Event, step int, text string) error {
	d, err := hook.Dispatch(x.snapshot(ctx), x.a.Hooks, hook.Payload{Event: kind, RunID: x.in.RunID, Step: step, Text: text})
	if err != nil {
		return err
	}
	switch d.Verdict {
	case hook.Wait:
		x.wait = &agent.Wait{Kind: d.Reason, Ref: d.Ref}
	case hook.Deny:
		return agent.ErrReview
	}
	return nil
}

func (x *run) stop(ctx context.Context) error {
	if x.cp.FinalSeq < 1 || x.cp.FinalSeq > int64(len(x.items)) {
		return agent.ErrContract
	}
	return x.checkHook(ctx, hook.Stop, x.cp.Steps, x.items[x.cp.FinalSeq-1].Text())
}

func (x *run) receive(ctx context.Context) (bool, error) {
	// Do not advance input cursors under an outstanding authorization. The
	// store must still see any intervening input when it fences the action.
	if len(x.cp.Pending) > 0 || x.cp.InFlight != nil {
		return false, nil
	}
	return x.poll(ctx)
}

// Only resume a fenced operation when an inbox actually advanced. A broken
// source must not turn a rejected commit into a busy loop.
func (x *run) acceptInput(ctx context.Context, cause error) error {
	fresh, err := x.receive(ctx)
	if err != nil || fresh {
		return err
	}
	return cause
}

func (x *run) poll(ctx context.Context) (bool, error) {
	batch, err := agent.Poll(ctx, x.in, &x.cp, x.items, x.Inbox, x.a.Sources)
	if err != nil || len(batch) == 0 {
		return false, err
	}
	if len(x.cp.Pending) > 0 {
		// Only restoration polls with outstanding calls. Reconcile durable
		// results before replacing any unstarted calls with receipts.
		receipts, err := x.interruptRestored(ctx)
		if err != nil {
			return false, err
		}
		batch = append(receipts, batch...)
	}
	x.cp.Completed, x.cp.FinalSeq = false, 0
	x.cp.Finalizing, x.cp.FinalAttempts, x.cp.Corrections = false, 0, 0
	if x.a.Budget.MaxSteps > 0 {
		x.cp.StepFloor = x.cp.Steps + 1
	}
	for i := range batch {
		x.state.Queue = append(x.state.Queue, x.cp.ItemSeq+int64(i)+1)
	}
	return true, x.commit(ctx, batch...)
}

func (x *run) input(ctx context.Context, tail string) (Input, error) {
	var items []agent.Item
	if f := x.finalPolicy(); x.cp.Finalizing && f != nil && f.Project != nil {
		ctx = x.snapshot(ctx)
		var err error
		items, err = f.Project(ctx, agent.Current(ctx))
		if err != nil {
			return Input{}, err
		}
	} else if x.state.Full {
		if x.recovered && x.state.Plan != nil && len(x.state.Skip) == 0 && x.in.Thread != nil && x.in.Thread.Key == x.state.Plan.Key {
			// The old prefix stays in the journal for auditing. A replacement
			// handle receives the current projection followed by this run's items.
			if x.state.HistoryCount < 0 || x.state.HistoryCount > len(x.items) {
				return Input{}, agent.ErrContract
			}
			items = append(slices.Clone(x.in.History), agent.View(x.items[x.state.HistoryCount:])...)
			x.state.Plan = x.in.Thread
		} else {
			items = agent.View(x.items)
		}
		if len(x.state.Skip) > 0 {
			items = slices.DeleteFunc(items, func(it agent.Item) bool { return slices.Contains(x.state.Skip, it.Seq) })
		}
	} else {
		for _, seq := range x.state.Queue {
			if seq < 1 || seq > int64(len(x.items)) {
				return Input{}, agent.ErrContract
			}
			items = append(items, x.items[seq-1])
		}
	}
	if id := x.cp.ApprovalCall; id != "" && x.ApprovalResume != "" {
		// A new user message can redirect or stop the work. Never override
		// it with a continuation instruction for an earlier request.
		receipt := slices.ContainsFunc(items, func(it agent.Item) bool {
			return it.Role == "tool" && it.CallID() == id
		})
		if receipt && !slices.ContainsFunc(x.state.Queue, func(seq int64) bool {
			return seq > 0 && seq <= int64(len(x.items)) && x.items[seq-1].Role == "user"
		}) {
			tail = strings.TrimSpace(tail + "\n" + x.ApprovalResume)
		}
	}
	if tail != "" {
		items = append(items, agent.Text("system", tail).WithTrustedInstruction(true))
	}
	input, err := x.prepare(ctx, items)
	if err != nil {
		return Input{}, err
	}
	if tail != "" {
		// Review may append notices after the trusted block. Keep them in
		// the input, and identify only the original block as instructions.
		i := len(items) - 1
		if i >= len(input.Messages) || !items[i].TrustedInstruction || input.Messages[i].Text() != tail {
			return Input{}, agent.ErrContract
		}
		block := input.Messages[i]
		copy(input.Messages[i:], input.Messages[i+1:])
		input.Messages[len(input.Messages)-1] = block
		input.Instruction = tail
	}
	if len(input.Messages) != len(items) || len(items) == 0 {
		return input, nil
	}
	if !x.cp.Finalizing && !x.state.Full && len(x.state.Queue) == 1 && (len(items) == 1 || len(items) == 2 && input.Instruction != "") {
		it := items[0]
		if it.Role == "tool" && it.Event != nil && it.Event.Kind == "tool_finished" && input.Messages[0].CallID() == it.CallID() {
			input.ResultName = it.Event.Tool
			if slices.Contains(x.state.Forwarded, it.CallID()) {
				input.ResultVia = callLoaded
			}
		}
	}
	return input, err
}

func (x *run) prepare(ctx context.Context, items []agent.Item) (Input, error) {
	ctx = x.snapshot(ctx)
	if x.a.Resolver != nil {
		var err error
		items, err = x.a.Resolver.Resolve(ctx, items)
		if err != nil {
			return Input{}, err
		}
	}
	if err := x.a.CheckInput(ctx, items); err != nil {
		return Input{}, err
	}
	if x.Prepare != nil {
		var err error
		items, err = x.Prepare(ctx, items)
		if err != nil {
			return Input{}, err
		}
	}
	messages, err := agent.PrepareMessages(ctx, x.Attachments, items)
	if err == nil && x.host.lists(callLoaded) {
		// Decorate the reviewed transport copy only. The original receipt
		// remains parseable by discovery on replay.
		for i, it := range items {
			if it.Role != "tool" || it.Event == nil || !x.executor.Discovery(it.Event.Tool) {
				continue
			}
			for _, p := range messages[i].Parts {
				if result := p.ToolResult; result != nil && !result.IsError {
					result.Content = append(result.Content, llm.Part{Type: "text", Text: "\n请用 " + callLoaded + " 调用，name 原样填写 functions[].name，arguments 填参数对象，无需再次加载。"})
				}
			}
		}
	}
	return Input{Messages: messages}, err
}
