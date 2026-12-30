package external_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"

	"github.com/dearsprout/sprout/internal/runtime/agent"
	ext "github.com/dearsprout/sprout/internal/runtime/engine/external"
	"github.com/dearsprout/sprout/internal/runtime/hook"
	"github.com/dearsprout/sprout/internal/runtime/job"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/runtime/tool"
	"github.com/dearsprout/sprout/internal/shared/toolresult"
)

type inputServer struct {
	local
	host ext.ToolHost
}

func (s *inputServer) Open(_ context.Context, h ext.ToolHost) (ext.ToolListener, error) {
	s.host = h
	return s, nil
}

// Model the store's two transaction boundaries independently of polling.
type inputLog struct {
	agent.MemoryLog
	pending     atomic.Bool
	failReserve bool
	onComplete  bool
}

func (l *inputLog) Commit(ctx context.Context, lease job.Lease, id string, items []agent.Item, cp agent.Checkpoint) error {
	if cp.InFlight != nil && l.failReserve {
		l.failReserve = false
		return job.ErrLease
	}
	if cp.Completed && l.onComplete {
		l.onComplete = false
		l.pending.Store(true)
	}
	if (cp.InFlight != nil || cp.Completed) && l.pending.Load() && cp.Offsets["1"] == 0 {
		return fmt.Errorf("fence: %w", agent.ErrInput)
	}
	return l.MemoryLog.Commit(ctx, lease, id, items, cp)
}

func (l *inputLog) source(after int64) ([]agent.Item, int64, error) {
	if !l.pending.Load() || after > 0 {
		return nil, after, nil
	}
	return []agent.Item{agent.Text("user", "first"), agent.Text("user", "second")}, 3, nil
}

func TestInputBeforeExternalDispatch(t *testing.T) {
	for _, mode := range []string{"live", "restart", "restart-race", "approval", "pretool"} {
		t.Run(mode, func(t *testing.T) {
			s, a, d, in := setup(t)
			lostLease := mode == "restart" || mode == "restart-race"
			restart := lostLease || mode == "approval"
			log, server := &inputLog{failReserve: lostLease}, &inputServer{}
			d.Log, d.Server = log, server
			a.Sources = []agent.Inbox{inbox(log.source)}
			a.Budget.MaxSteps, a.Budget.MaxToolCalls = 1, 1
			s.steer = func(ext.Input) error { return ext.ErrSteerUnsupported }
			var writes atomic.Int32
			register(t, a, "write", false, func(ctx context.Context, act tool.Action) (tool.Result, error) {
				if act.Arguments != `{"new":true}` || agent.Current(ctx).Cursor.Offsets["1"] != 3 {
					t.Error("dispatched stale action")
				}
				writes.Add(1)
				return tool.Result{Text: "saved"}, nil
			})
			a.Hooks = []hook.Hook{{Event: hook.PreToolUse, Handler: func(ctx context.Context, p hook.Payload) (hook.Decision, error) {
				if mode == "restart-race" && !log.failReserve {
					// Arrive after the restoration poll, before the new reservation.
					log.pending.Store(true)
				}
				if mode == "approval" && !log.pending.Swap(true) {
					return hook.Decision{Verdict: hook.Wait, Ref: "ask"}, nil
				}
				if mode == "pretool" && !log.pending.Swap(true) {
					return hook.Decision{}, &agent.PersistenceError{Cause: agent.ErrInput}
				}
				return hook.Decision{Verdict: hook.Next}, nil
			}}}
			s.prompt = func(ctx context.Context, _ ext.Endpoint, n int, ch chan<- ext.Event) {
				if n == 0 {
					if mode == "live" || mode == "restart" {
						log.pending.Store(true)
					}
					got, err := server.host.Call(ctx, "write", json.RawMessage(`{}`))
					if restart {
						<-ctx.Done()
						return
					}
					if err != nil || !got.IsError || !strings.Contains(got.Text, "input") {
						t.Errorf("missing live interruption receipt: %+v %v", got, err)
					}
					reply(ch, "stale")
					return
				}
				got, err := server.host.Call(ctx, "write", json.RawMessage(`{"new":true}`))
				if err != nil || got.IsError || got.Text != "saved" {
					t.Errorf("new action: %+v %v", got, err)
				}
				reply(ch, "done")
			}
			run := func() (agent.RunResult, error) { return ext.NewRunner(d).Run(t.Context(), a, in, nil) }
			if restart {
				out, err := run()
				if lostLease && !errors.Is(err, job.ErrLease) || mode == "approval" && (err != nil || out.Wait == nil) {
					t.Fatal(out.Status, err)
				}
				cp, _, _, err := log.Load(t.Context(), in.RunID)
				if err != nil || len(cp.Pending) != 1 || cp.InFlight != nil || cp.Offsets["1"] != 0 {
					t.Fatal("wrong restart checkpoint", err)
				}
			}
			out, err := run()
			if err != nil || out.Status != "completed" || out.Final[0].Text() != "done" || writes.Load() != 1 {
				t.Fatalf("status=%s writes=%d err=%v", out.Status, writes.Load(), err)
			}
			cp, items, _, err := log.Load(t.Context(), in.RunID)
			if err != nil || cp.Offsets["1"] != 3 || cp.ToolCalls != 1 || cp.InFlight != nil || len(cp.Pending) != 0 || cp.ApprovalCall != "" {
				t.Fatal("wrong final cursor", err)
			}
			var receipts []agent.Item
			for _, it := range items {
				if it.Role == "tool" {
					receipts = append(receipts, it)
				}
			}
			if len(receipts) != 2 || receipts[0].ToolOutcome != toolresult.ToolNotDispatched || receipts[1].ToolOutcome != toolresult.ToolCompleted || receipts[0].CallID() == receipts[1].CallID() {
				t.Fatalf("receipts: %+v", receipts)
			}
			want := []string{"first", "second"}
			if restart {
				want = append([]string{receipts[0].Text()}, want...)
			}
			if len(s.inputs) != 2 || !slices.Equal(texts(s.inputs[1]), want) || s.inputs[1].Instruction != "" {
				t.Fatalf("wrong delivery: %v", s.inputs)
			}
		})
	}
}

func TestExternalInputAtCompletion(t *testing.T) {
	for _, mode := range []string{"validate", "submit", "text", "terminal", "silent", "stop"} {
		t.Run(mode, func(t *testing.T) {
			s, a, d, in := setup(t)
			log, server := &inputLog{onComplete: mode == "text" || mode == "terminal" || mode == "silent"}, &inputServer{}
			d.Log, d.Server = log, server
			a.Sources = []agent.Inbox{inbox(log.source)}
			s.steer = func(ext.Input) error { return ext.ErrSteerUnsupported }
			var executed atomic.Int32
			register(t, a, "finish", false, func(context.Context, tool.Action) (tool.Result, error) {
				executed.Add(1)
				return tool.Result{Text: `{"finish":true}`}, nil
			})
			a.Output = &agent.OutputSpec{Validate: func(_ context.Context, it agent.Item) (agent.Validation, error) {
				if (mode == "submit" || mode == "validate") && !log.pending.Swap(true) {
					return agent.Validation{}, agent.ErrInput
				}
				return agent.Validation{}, nil
			}}
			if mode == "silent" {
				a.Output.SilentTool = "finish"
			} else if mode == "terminal" || mode == "submit" {
				a.Output.TerminalTool = "finish"
			}
			a.Hooks = []hook.Hook{{Event: hook.Stop, Handler: func(_ context.Context, p hook.Payload) (hook.Decision, error) {
				if mode == "stop" && !log.pending.Swap(true) {
					return hook.Decision{}, agent.ErrInput
				}
				if p.Text != "done" {
					t.Errorf("published stale answer %q", p.Text)
				}
				return hook.Decision{}, nil
			}}}
			s.prompt = func(ctx context.Context, _ ext.Endpoint, n int, ch chan<- ext.Event) {
				if n != 0 {
					reply(ch, "done")
					return
				}
				if mode == "silent" || mode == "submit" || mode == "terminal" {
					got, err := server.host.Call(ctx, "finish", json.RawMessage(`{}`))
					if err != nil || got.IsError == (mode == "silent") {
						t.Errorf("wrong live receipt: %+v %v", got, err)
					}
				}
				reply(ch, "stale")
			}
			got, err := ext.NewRunner(d).Run(t.Context(), a, in, nil)
			if err != nil || got.Status != "completed" || len(s.inputs) != 2 || !slices.Equal(texts(s.inputs[1]), []string{"first", "second"}) {
				t.Fatal(got.Status, len(s.inputs), err)
			}
			cp, items, _, err := log.Load(t.Context(), in.RunID)
			if err != nil || int64(len(items)) != cp.ItemSeq || cp.Offsets["1"] != 3 || !cp.Completed || cp.InFlight != nil || len(cp.Pending) != 0 || cp.Corrections != 0 {
				t.Fatal("invalid final cursor", err)
			}
			var outcomes []toolresult.Outcome
			for _, it := range items {
				if it.Role == "tool" {
					outcomes = append(outcomes, it.ToolOutcome)
				}
			}
			switch mode {
			case "silent":
				if executed.Load() != 1 || !slices.Equal(outcomes, []toolresult.Outcome{toolresult.ToolCompleted}) {
					t.Fatal(executed.Load(), outcomes)
				}
			case "terminal", "submit":
				if executed.Load() != 0 || !slices.Equal(outcomes, []toolresult.Outcome{toolresult.ToolNotDispatched}) {
					t.Fatal(executed.Load(), outcomes)
				}
			}
		})
	}
}

func TestFencedToolSteersOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, a, d, in := setup(t)
		log, server := &inputLog{}, &inputServer{}
		d.Log, d.Server = log, server
		a.Sources = []agent.Inbox{inbox(log.source)}
		register(t, a, "write", false, func(context.Context, tool.Action) (tool.Result, error) {
			t.Error("old batch executed")
			return tool.Result{}, nil
		})
		steered := make(chan struct{})
		s.steer = func(input ext.Input) error {
			if !slices.Equal(texts(input), []string{"first", "second"}) {
				t.Errorf("wrong steering: %v", texts(input))
			}
			close(steered)
			return nil
		}
		s.prompt = func(ctx context.Context, _ ext.Endpoint, n int, ch chan<- ext.Event) {
			log.pending.Store(true)
			for range 2 {
				got, err := server.host.Call(ctx, "write", json.RawMessage(`{}`))
				if err != nil || !got.IsError || !strings.Contains(got.Text, "input") {
					t.Errorf("wrong receipt: %+v %v", got, err)
				}
			}
			select {
			case <-steered:
				reply(ch, "done")
			case <-ctx.Done():
			}
		}
		out, err := ext.NewRunner(d).Run(t.Context(), a, in, nil)
		if err != nil || out.Status != "completed" || len(s.inputs) != 1 {
			t.Fatal(out.Status, err)
		}
	})
}

type inputReceipts struct{ tool.ReceiptStore }

func (inputReceipts) Lookup(_ context.Context, c tool.Call) (tool.Result, bool, error) {
	if c.ID == "saved" {
		return tool.Result{Text: "original receipt"}, true, nil
	}
	return tool.Result{}, false, nil
}

func TestExternalRestoredBatchPreservesReceipts(t *testing.T) {
	s, a, d, in := setup(t)
	log := &inputLog{}
	log.pending.Store(true)
	d.Log, d.Server = log, &local{}
	a.Sources, a.Receipts = []agent.Inbox{inbox(log.source)}, inputReceipts{}
	register(t, a, "read", true, func(context.Context, tool.Action) (tool.Result, error) {
		t.Error("replayed old read")
		return tool.Result{}, nil
	})
	cp := agent.Checkpoint{Runtime: d.Name, Model: a.Model.Ref, PendingStep: 1, Steps: 1, Versions: map[string]string{"read": "one"},
		Resume: json.RawMessage(`{"ThreadID":"thread","Parallel":["parallel"]}`), InFlight: &agent.InFlightCall{ID: "started", Annotations: tool.Annotations{ReadOnly: true}}}
	var items []agent.Item
	for _, id := range []string{"started", "parallel", "saved", "unstarted"} {
		call := llm.ToolCall{ID: id, Name: "read", Arguments: "{}"}
		cp.Pending = append(cp.Pending, call)
		items = append(items, agent.Assistant("", tool.Call{ToolCall: call, Step: 1}))
	}
	agent.Sequence(&cp, in, items)
	if err := log.MemoryLog.Commit(t.Context(), in.Lease, in.RunID, items, cp); err != nil {
		t.Fatal(err)
	}
	s.prompt = func(_ context.Context, _ ext.Endpoint, _ int, ch chan<- ext.Event) { reply(ch, "done") }
	out, err := ext.NewRunner(d).Run(t.Context(), a, in, nil)
	if err != nil || out.Status != "completed" || len(s.inputs) != 1 {
		t.Fatal(out.Status, err)
	}
	if !slices.Equal(texts(s.inputs[0]), []string{tool.ErrUncertain.Error(), tool.ErrUncertain.Error(), "original receipt", "new input arrived before dispatch", "first", "second"}) {
		t.Fatal(texts(s.inputs[0]))
	}
	for i, want := range []toolresult.Outcome{toolresult.ToolUnknown, toolresult.ToolUnknown, toolresult.ToolCompleted, toolresult.ToolNotDispatched} {
		if it := out.Items[i+len(cp.Pending)]; it.ToolOutcome != want || it.CallID() != cp.Pending[i].ID {
			t.Fatalf("receipt %d: %+v", i, it)
		}
	}
}
