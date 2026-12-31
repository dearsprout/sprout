package builtin

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/dearsprout/sprout/internal/runtime/agent"
	retry "github.com/dearsprout/sprout/internal/runtime/agent/retry"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/shared/toolresult"
)

func (x *execution) finalPolicy() *agent.FinalPolicy {
	if o := x.a.Output; o != nil {
		return o.Final
	}
	return nil
}

func contextTooLong(err error) bool {
	var h *llm.HTTPError
	var p *llm.ProviderError
	return errors.As(err, &h) && strings.Contains(h.ResponseSummary, "context_length_exceeded") || errors.As(err, &p) && strings.Contains(p.Label, "context_length_exceeded")
}

func (x *execution) step(ctx context.Context) error {
	cp, b := &x.cp, x.a.Budget
	if cp.Rejection != "" {
		return &agent.OutputError{Hint: cp.Rejection}
	}
	if cp.Inference.Active && cp.Inference.Visible {
		return errors.New("model inference was interrupted after visible output; automatic retry suppressed")
	}
	limit := cp.StepLimit(b)
	f := x.finalPolicy()
	if f != nil && (cp.Steps >= limit || b.ReserveLast && (cp.Steps+1 >= limit || b.MaxAttempts > 0 && cp.Attempts+1 >= b.MaxAttempts || b.MaxToolCalls > 0 && cp.ToolCalls >= b.MaxToolCalls)) {
		cp.Finalizing = true
	}
	if b.MaxAttempts > 0 && cp.Attempts >= b.MaxAttempts || cp.Steps >= limit && !cp.Finalizing || cp.Finalizing && (f == nil || cp.FinalAttempts >= f.Attempts && !cp.Inference.Active) {
		return agent.ErrBudget
	}
	if cp.Finalizing && !cp.Inference.Active {
		cp.FinalAttempts++
	}
	ctx = x.context(ctx)
	q, err := x.request(ctx)
	if err != nil {
		return err
	}
	if err = x.start(ctx); err != nil {
		return err
	}
	retries := b.Retries
	if retries == nil {
		n := b.MaxRetries
		retries = retry.RetryPolicy{retry.RetryProvider: n, retry.RetryProtocol: n, retry.RetryThinkingOnly: n, retry.RetryOutputLimit: n}
	}
	plan := inference{Client: x.r.LLM, Request: q, Input: x.input, Options: stepOptions{
		retryObserver: x, Retries: retries, RetryState: &cp.Inference.Recovery,
	}, Notice: func() string {
		if s := b.Notices[cp.Inference.Recovery.Last]; s != "" {
			return "\n" + s
		}
		return ""
	}}
	var revision string
	if o := x.a.Output; o != nil && o.DuplicateText != "" && cp.ReconsideredAt == 0 && (b.MaxAttempts == 0 || cp.Attempts < b.MaxAttempts) {
		plan.Withhold = func(m llm.Message) bool {
			if len(m.Calls()) == 0 && strings.TrimSpace(m.Text()) == o.DuplicateText {
				revision = o.DuplicateHint
			}
			return revision != ""
		}
	}
	var stream agent.EventSink
	var events []agent.Item
	if x.sink != nil && !cp.Finalizing {
		stream = func(e agent.Event) error {
			if e.Kind == agent.TextDelta || e.Kind == agent.ItemCompleted {
				if !cp.Inference.Visible {
					cp.Inference.Visible = true
					if err := x.commit(ctx); err != nil {
						return err
					}
				}
				events = append(events, agent.Item{Event: &e})
			}
			return x.sink(e)
		}
	}
	var response llm.Response
	for pass := 0; ; pass++ {
		current := agent.WithSnapshot(ctx, agent.Snapshot{Cursor: *cp, Items: x.input})
		attempt, stop := x.interruptible(current)
		response, err = plan.complete(attempt, x.a, x.in.RunID, cp.Steps+1, stream)
		stop(nil)
		if errors.Is(context.Cause(attempt), agent.ErrInput) && ctx.Err() == nil {
			return agent.ErrInput
		}
		if pass != 0 || !contextTooLong(err) || !x.CanRetry(err) || ctx.Err() != nil || cp.Inference.Recovery.Exhausted != "" || (b.MaxAttempts > 0 && cp.Attempts >= b.MaxAttempts) {
			break
		}
		// Retry inference only when the committed view actually shrank.
		before := cp.ItemSeq
		if e := x.compactHistory(ctx, true); e != nil {
			return e
		}
		if before == cp.ItemSeq {
			break
		}
		plan.Request, err = x.request(x.context(ctx))
		if err != nil {
			return err
		}
		plan.Input = x.input
		if err = x.BeforeRetry(ctx); err != nil {
			return err
		}
	}
	if err != nil {
		var protocol *llm.ProtocolError
		if x.a.Output == nil || x.a.Output.Validate == nil || !(errors.Is(err, llm.ErrEmptyReply) || errors.As(err, &protocol) && protocol.Kind == llm.ThinkingOnly) {
			return err
		}
		response.Message = llm.Text("assistant", "")
	}
	cp.Steps++
	cp.Usage.Add(response.Usage)
	cp.Inference = agent.InferenceState{Attempt: cp.Inference.Attempt}
	it := agent.Item{Source: "model", Message: response.Message, ToolRound: cp.Steps}
	if revision != "" {
		// Charge the inference and persist the one-shot decision before retrying.
		// No stream item or completion event is attached to the discarded answer.
		cp.ReconsideredAt = cp.Steps
		if cp.Finalizing {
			cp.FinalAttempts--
		} else {
			cp.StepFloor = max(cp.StepFloor, cp.Steps+1)
		}
		hint := agent.Text("system", revision).WithTrustedInstruction(true)
		return x.commit(ctx, it, hint)
	}
	calls := it.Calls()
	o := x.a.Output
	terminal := false
	if o != nil && o.TerminalTool != "" {
		for _, c := range calls {
			terminal = terminal || !c.NameInferred && c.Name == o.TerminalTool && slices.ContainsFunc(q.Tools, func(d llm.Tool) bool { return d.Name == c.Name })
		}
	}
	if len(calls) > 0 && !terminal && (o == nil || o.Proposal == nil) && q.ToolChoice.Mode != "none" && !(cp.Finalizing && len(f.Tools) <= 1) {
		if x.executor == nil && len(x.a.Tools) == 0 {
			return errors.New("unexpected tool call")
		}
		discovery := true
		cp.PendingStep = cp.Steps
		for _, c := range calls {
			if c.NameInferred || cp.Versions[c.Name] == "" || x.executor == nil || !x.executor.Discovery(c.Name) {
				discovery = false
			}
			cp.Pending = append(cp.Pending, c.ToolCall)
			events = append(events, agent.Item{Event: &agent.Event{Kind: "tool_call_started", CallID: c.ID, Tool: c.Name}})
		}
		if discovery {
			cp.DiscoverySteps++
		}
		return x.commit(ctx, append(events, it)...)
	}
	if len(calls) > 0 && o == nil {
		return errors.New("unexpected tool call")
	}
	v, err := agent.ValidateOutput(x.context(ctx), o, it)
	if err != nil {
		return err
	}
	if v.Finalize || v.Hint != "" {
		if v.Finalize {
			cp.Finalizing = true
		}
		cp.Corrections++
		if terminal {
			cp.ToolCalls++
			if cp.ToolCalls > b.MaxToolCalls {
				if err := x.commit(ctx); err != nil {
					return err
				}
				return agent.ErrBudget
			}
		}
		if b.MaxCorrections > 0 && cp.Corrections >= b.MaxCorrections {
			cp.Rejection = v.Hint
			if err := x.commit(ctx); err != nil {
				return err
			}
			return &agent.OutputError{Hint: cp.Rejection}
		}
		if cp.Finalizing && (f == nil || cp.FinalAttempts >= f.Attempts) {
			cp.Rejection = v.Hint
			if cp.Rejection == "" {
				cp.Rejection = agent.ErrBudget.Error()
			}
			if err := x.commit(ctx); err != nil {
				return err
			}
			return fmt.Errorf("%w: %s", agent.ErrBudget, cp.Rejection)
		}
		batch := []agent.Item{}
		if len(calls) > 0 {
			batch = append(batch, it)
			for _, c := range calls {
				batch = append(batch, agent.ToolResult(c.ID, c.Step, toolresult.ToolNotDispatched, v.Hint))
			}
		} else {
			if strings.TrimSpace(it.Text()) != "" {
				batch = append(batch, it)
			}
			if v.Hint != "" && (!cp.Finalizing || f.Project == nil) {
				batch = append(batch, agent.Text("system", v.Hint))
			}
		}
		return x.commit(ctx, batch...)
	}
	if terminal {
		if cp.ToolCalls > b.MaxToolCalls {
			return agent.ErrBudget
		}
		if len(calls) != 1 {
			return errors.New("terminal call must be alone")
		}
		events = append(events, it)
		cp.ToolCalls++
		it = agent.ToolResult(calls[0].ID, cp.Steps, toolresult.ToolCompleted, string(v.Structured))
	}
	it.Structured = v.Structured
	cp.Completed = true
	cp.FinalSeq = cp.ItemSeq + int64(len(events)) + 1
	it.Event = &agent.Event{Kind: "completed"}
	return x.commit(ctx, append(events, it)...)
}

func (x *execution) start(ctx context.Context) error {
	cp, b := &x.cp, x.a.Budget
	if b.MaxAttempts > 0 && cp.Attempts >= b.MaxAttempts {
		return agent.ErrBudget
	}
	cp.Attempts++
	cp.Inference.Active = true
	cp.Inference.Attempt++
	return x.commit(ctx, agent.Item{Event: &agent.Event{Kind: "step_started"}})
}

func (x *execution) Observe(m retry.StepObservation) {
	if x.sink != nil && x.a.Contract != "" {
		_ = x.sink(agent.Event{Kind: "metric", Metric: &m})
	}
}
func (x *execution) BeforeRetry(ctx context.Context) error {
	x.cp.Inference.Retries++
	return x.start(ctx)
}
func (x *execution) OnExhausted(ctx context.Context) error { return x.commit(ctx) }
func (x *execution) CanRetry(err error) bool {
	var stream *agent.StreamError
	if errors.As(err, &stream) || x.cp.Inference.Visible {
		return false
	}
	if !x.cp.Finalizing || x.a.Budget.ReserveLast {
		return true
	}
	var protocol *llm.ProtocolError
	f := x.finalPolicy()
	return f != nil && f.RetryProvider && !errors.As(err, &protocol)
}

// Only the private inference attempt is interruptible. The main loop reads
// committed input and resumes with the same tool receipts and run lease.
func (x *execution) interruptible(ctx context.Context) (context.Context, context.CancelCauseFunc) {
	attempt, cancel := context.WithCancelCause(ctx)
	for i, source := range x.a.Sources {
		waiter, ok := source.(interface {
			WaitForInput(context.Context, int64) bool
		})
		if !ok {
			continue
		}
		after := x.cp.Offsets[strconv.Itoa(i+1)]
		go func() {
			if waiter.WaitForInput(attempt, after) {
				cancel(agent.ErrInput)
			}
		}()
	}
	return attempt, cancel
}
