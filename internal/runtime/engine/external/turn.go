package external

import (
	"context"
	"crypto/rand"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/agent/retry"
	"github.com/dearsprout/sprout/internal/runtime/hook"
	"github.com/dearsprout/sprout/internal/runtime/llm"
)

func (x *run) emit(kind agent.EventKind, text string) error {
	if x.sink == nil {
		return nil
	}
	e := agent.Event{RunID: x.in.RunID, Kind: kind, Text: text, AttemptID: x.attemptID, Attempt: x.cp.Attempts, Step: x.cp.Steps, Labels: x.in.Labels}
	if kind == agent.TextDelta || kind == agent.ItemCompleted {
		if x.itemID == "" {
			x.itemID = rand.Text()
		}
		e.ItemID = x.itemID
		if kind == agent.ItemCompleted {
			x.itemID = ""
		}
	}
	if err := x.sink(e); err != nil {
		return &agent.StreamError{Cause: err}
	}
	return nil
}

// One observation covers one turn, which may hold several model requests.
func (x *run) observe(started time.Time, before llm.Usage, err error) {
	if x.sink == nil || x.a.Contract == "" {
		return
	}
	u := x.cp.Usage
	m := retry.StepObservation{
		InputTokens: u.InputTokens - before.InputTokens, CachedInputTokens: u.CachedInputTokens - before.CachedInputTokens,
		OutputTokens: u.OutputTokens - before.OutputTokens, ReasoningTokens: u.ReasoningTokens - before.ReasoningTokens,
		Attempt: x.cp.Attempts, DurationMS: time.Since(started).Milliseconds(),
	}
	switch {
	case errors.Is(err, context.Canceled):
		m.ErrorKind = "cancelled"
	case errors.Is(err, context.DeadlineExceeded):
		m.ErrorKind = "timeout"
	case err != nil:
		m.ErrorKind = "model_error"
	}
	_ = x.sink(agent.Event{Kind: "metric", Metric: &m})
}

// The loop owns all checkpoint writes. A waiting writer closes admission to
// later reads until the current read group drains.
func (x *run) turn(parent context.Context, input Input) (err error) {
	if x.a.Model.Timeout > 0 {
		var stop context.CancelFunc
		parent, stop = context.WithTimeout(parent, x.a.Model.Timeout)
		defer stop()
	}
	intermediate := slices.ContainsFunc(x.a.Hooks, func(h hook.Hook) bool { return h.Event == hook.Intermediate })
	x.cp.Attempts++
	x.cp.Steps++
	if !x.cp.Inference.Active {
		x.cp.Inference = agent.InferenceState{}
	}
	x.cp.Inference.Active, x.cp.Inference.Attempt = true, x.cp.Attempts
	if err := x.commit(parent, agent.Item{Event: &agent.Event{Kind: "step_started"}}); err != nil {
		return err
	}
	x.attemptID, x.itemID = rand.Text(), ""
	started, used := time.Now(), x.cp.Usage
	defer func() { x.observe(started, used, err) }()
	if err := x.emit(agent.InferenceStarted, ""); err != nil {
		return err
	}
	complete := false
	defer func() {
		if !complete {
			_ = x.emit(agent.InferenceComplete, "")
		}
	}()
	ctx, cancel := context.WithCancel(parent)
	w := workers{reserves: make(chan reservation), results: make(chan finished)}
	ended := false
	defer func() {
		cancel()
		if !ended {
			cleanup, stop := context.WithTimeout(context.WithoutCancel(parent), 5*time.Second)
			defer stop()
			_ = x.thread.Cancel(cleanup)
			if x.parked != nil {
				x.parked.reply <- ToolResult{Text: "waiting", IsError: true}
			}
		}
		w.Wait()
	}()
	events, err := x.thread.Prompt(ctx, input)
	if err != nil {
		return err
	}
	if events == nil {
		return Interrupted
	}
	x.state.Full, x.state.Queue, x.state.Skip = false, nil, nil
	x.cp.ApprovalCall = ""
	x.state.Forwarded = nil
	x.state.Fragments, x.rendered = x.rendered, nil
	x.trackThread(false, true)
	if err := x.commit(ctx); err != nil {
		return err
	}
	var tick <-chan time.Time
	if x.Inbox != nil && !x.in.Volatile || len(x.a.Sources) > 0 {
		ticker := time.NewTicker(250 * time.Millisecond)
		defer ticker.Stop()
		tick = ticker.C
	}
	var blocked *request
	var pendingInput error
	var message output
	native := newNative()
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		if x.wait != nil || x.cp.Completed {
			return nil
		}
		calls := x.host.calls
		if blocked != nil && len(x.cp.Pending) == 0 {
			q := blocked
			blocked = nil
			if err := x.start(ctx, &w, q); err != nil {
				return err
			}
			if !x.cp.Inference.Active {
				return nil
			}
			continue
		}
		// Drain already queued driver messages before accepting an MCP call.
		if intermediate && len(events) > 0 || blocked != nil || pendingInput != nil || len(x.cp.Pending) > 0 && !x.independent(x.cp.Pending[0].Name) {
			calls = nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case q := <-calls:
			if intermediate {
				if message.text.Len() > 0 {
					if err := message.done(ctx, x, ""); err != nil {
						return err
					}
				}
				// A turn may span several tools. The preceding message has
				// its own journal sequence and cannot also be the final reply.
				if !message.held && strings.TrimSpace(message.last.Text()) != "" {
					if err := x.checkHook(ctx, hook.Intermediate, int(message.last.Seq), message.last.Text()); err != nil || x.wait != nil {
						return err
					}
				}
				message = output{}
			}
			if len(x.cp.Pending) > 0 && !x.independent(q.name) {
				blocked = q
				continue
			}
			if err := x.start(ctx, &w, q); err != nil {
				return err
			}
			if !x.cp.Inference.Active {
				return nil
			}
		case r := <-w.reserves:
			err := pendingInput
			if err == nil {
				err = x.reserve(ctx, r.action)
			}
			r.reply <- err
			if errors.Is(err, agent.ErrInput) {
				pendingInput = err
			} else if err != nil {
				return err
			}
		case f := <-w.results:
			if f.interrupted {
				pendingInput = f.err
				x.remove(f.call)
				if err := x.receipt(ctx, f.call, interruptedResult(), f.request); err != nil {
					return err
				}
			} else if f.err != nil {
				return f.err
			} else if err := x.record(ctx, f.call, f.result, f.request); err != nil {
				return err
			}
			if pendingInput != nil && len(x.cp.Pending) == 0 {
				if err := x.acceptInput(ctx, pendingInput); err != nil {
					return err
				}
				pendingInput = nil
			}
		case <-tick:
			if _, err := x.receive(ctx); err != nil {
				return err
			}
			if len(x.state.Queue) == 0 {
				continue
			}
			// Steering has no instruction channel. Keep the batch in the
			// journal until Prompt can deliver its guidance alongside it.
			if x.state.Plan != nil && slices.ContainsFunc(x.state.Queue, func(seq int64) bool {
				return seq > 0 && seq <= int64(len(x.items)) && len(x.items[seq-1].Guidance) > 0
			}) {
				tick = nil
				continue
			}
			extra, err := x.input(ctx, "")
			if err != nil {
				return err
			}
			err = x.thread.Steer(ctx, extra)
			if errors.Is(err, ErrSteerUnsupported) {
				tick = nil
				continue
			}
			if err != nil {
				return err
			}
			x.state.Queue = nil
			if err = x.commit(ctx); err != nil {
				return err
			}
		case e, ok := <-events:
			if err := ctx.Err(); err != nil {
				return err
			}
			if !ok {
				return Interrupted
			}
			switch e.Kind {
			case Compacted, Usage:
				if e.Kind == Compacted {
					x.state.Fragments = nil
				} else {
					x.cp.Usage.Add(e.Usage)
					x.state.Total.Add(e.Usage)
				}
				x.trackThread(false, true)
				err = x.commit(ctx)
			case TextDelta:
				err = message.delta(ctx, x, e.Text)
			case ReasoningDone:
				// Only inspect material the provider actually returns. Keep it
				// out of published events and persisted conversation items.
				it := agent.Text("assistant", "").WithReasoning(e.Text)
				err = x.a.CheckOutput(x.snapshot(ctx), it.Message, x.cp.Attempts)
			case MessageDone:
				err = message.done(ctx, x, e.Text)
			case Permission, ToolStarted, ToolFinished:
				err = native.handle(ctx, x, e)
			case TurnFailed:
				switch e.Failure {
				case Quota:
					if e.ResetsAt > 0 {
						return &Limit{ResetsAt: time.Unix(e.ResetsAt, 0)}
					}
					return Quota
				case NotLoggedIn, Interrupted, ContextLimit, NotInstalled:
					return e.Failure
				default:
					return Other
				}
			case TurnDone:
				ended = true
				if len(x.cp.Pending) > 0 || blocked != nil {
					return errActiveCalls
				}
				if message.text.Len() > 0 {
					if err = message.done(ctx, x, ""); err != nil {
						return err
					}
				}
				complete = true
				if err = x.emit(agent.InferenceComplete, ""); err != nil {
					return err
				}
				x.cp.Inference.Active = false
				if _, err = x.receive(ctx); err != nil {
					return err
				}
				if len(x.state.Queue) > 0 {
					return x.commit(ctx)
				}
				err = message.finish(ctx, x)
				if errors.Is(err, agent.ErrInput) {
					return x.acceptInput(ctx, err)
				}
				return err
			default:
				return Other
			}
			if err != nil {
				return err
			}
		}
	}
}

func (x *run) start(ctx context.Context, w *workers, q *request) error {
	c, err := x.admit(ctx, q)
	if err != nil || c.ID == "" {
		return err
	}
	if x.state.Output {
		return x.submission(ctx, c, q)
	}
	w.start(ctx, x, q, c)
	return nil
}

type output struct {
	text strings.Builder
	last agent.Item
	held bool
}

func (x *run) revision() bool {
	o := x.a.Output
	return o != nil && o.DuplicateText != "" && o.DuplicateHint != "" && x.cp.ReconsideredAt == 0 &&
		(x.a.Budget.MaxAttempts == 0 || x.cp.Attempts < x.a.Budget.MaxAttempts)
}
func (m *output) delta(ctx context.Context, x *run, s string) error {
	if m.text.Len()+len(s) > 16<<20 {
		return agent.ErrBudget
	}
	m.text.WriteString(s)
	if len(x.a.ReviewOutput) > 0 || x.revision() {
		return nil
	}
	return x.publish(ctx, s)
}
func (x *run) publish(ctx context.Context, s string) error {
	if s == "" || x.sink == nil {
		return nil
	}
	if !x.cp.Inference.Visible {
		x.cp.Inference.Visible = true
		if err := x.commit(ctx); err != nil {
			return err
		}
	}
	return x.emit(agent.TextDelta, s)
}

func (m *output) done(ctx context.Context, x *run, text string) error {
	if text == "" {
		text = m.text.String()
	}
	if len(text) > 16<<20 {
		return agent.ErrBudget
	}
	it := agent.Text("assistant", text)
	it.ToolRound = x.cp.Steps
	if err := x.a.CheckOutput(x.snapshot(ctx), it.Message, x.cp.Attempts); err != nil {
		return err
	}
	m.held = x.revision() && strings.TrimSpace(text) == x.a.Output.DuplicateText
	if !m.held {
		it.Event = &agent.Event{Kind: agent.ItemCompleted}
	}
	// Preserve each accepted message even if the driver dies between
	// message completion and the turn boundary, or a tool parks the run.
	if err := x.commit(ctx, it); err != nil {
		return err
	}
	m.last = x.items[len(x.items)-1]
	if !m.held {
		if len(x.a.ReviewOutput) > 0 || x.revision() || m.text.Len() == 0 {
			if err := x.publish(ctx, text); err != nil {
				return err
			}
		}
		if err := x.emit(agent.ItemCompleted, ""); err != nil {
			return err
		}
	}
	m.text.Reset()
	return nil
}

func (m *output) finish(ctx context.Context, x *run) error {
	if m.last.Role == "" {
		if err := m.done(ctx, x, ""); err != nil {
			return err
		}
	}
	if m.held {
		x.cp.ReconsideredAt = x.cp.Steps
		hint := agent.Text("system", x.a.Output.DuplicateHint).WithTrustedInstruction(true)
		x.state.Queue = append(x.state.Queue, x.cp.ItemSeq+1)
		return x.commit(ctx, hint)
	}
	v, err := agent.ValidateOutput(x.snapshot(ctx), x.a.Output, m.last)
	if err != nil {
		return err
	}
	if v.Hint != "" || v.Finalize {
		return x.correct(ctx, v, agent.Text("system", v.Hint))
	}
	if len(v.Structured) == 0 {
		x.cp.Completed = true
		x.cp.FinalSeq = m.last.Seq
		return x.commit(ctx, agent.Item{Event: &agent.Event{Kind: "completed"}})
	}
	// The structured projection was unknown when the message was accepted.
	// Replace it in the view without mutating the original journal item.
	seq := m.last.Seq
	m.last.Revise()
	m.last.Replaces = []int64{seq}
	m.last.Structured = v.Structured
	return x.commit(ctx, x.final(m.last, 0))
}

func (x *run) correct(ctx context.Context, v agent.Validation, batch ...agent.Item) error {
	x.cp.Corrections++
	x.cp.Inference.Active = false
	if v.Finalize && x.finalPolicy() != nil {
		x.cp.Finalizing = true
	}
	if x.cp.Finalizing && len(batch) == 1 && batch[0].Role != "tool" && (v.Hint == "" || x.finalPolicy().Project != nil) {
		batch = nil
	}
	if v.Hint == "" && !x.cp.Finalizing || x.cp.Finalizing && x.cp.FinalAttempts >= x.finalPolicy().Attempts || x.a.Budget.MaxCorrections > 0 && x.cp.Corrections >= x.a.Budget.MaxCorrections {
		x.cp.Rejection = v.Hint
		if x.cp.Rejection == "" {
			x.cp.Rejection = agent.ErrBudget.Error()
		}
		if err := x.commit(ctx, batch...); err != nil {
			return err
		}
		return &agent.OutputError{Hint: x.cp.Rejection}
	}
	if len(batch) > 0 {
		x.state.Queue = append(x.state.Queue, x.cp.ItemSeq+int64(len(batch)))
	}
	return x.commit(ctx, batch...)
}

func (x *run) final(it agent.Item, before int) agent.Item {
	x.cp.Completed = true
	x.cp.Inference.Active = false
	x.cp.FinalSeq = x.cp.ItemSeq + int64(before) + 1
	it.Event = &agent.Event{Kind: "completed"}
	return it
}
