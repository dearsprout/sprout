package production

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/bootstrap/testdata/runtimetest"
	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/job"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
)

type journal struct {
	mu    sync.Mutex
	rows  map[string]json.RawMessage
	after func([]runagent.Item) error
	log   runagent.MemoryLog
}

func (j *journal) Load(_ context.Context, k string) (json.RawMessage, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	return append(json.RawMessage(nil), j.rows[k]...), nil
}
func (j *journal) Save(_ context.Context, k string, v json.RawMessage) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.rows == nil {
		j.rows = map[string]json.RawMessage{}
	}
	j.rows[k] = append(json.RawMessage(nil), v...)

	return nil
}
func definition() Definition {
	return Definition{ID: "child", Role: "researcher", Model: "fixture", System: "Read, then finish", Input: json.RawMessage(`{"subject":"A"}`), MaxAttempts: 4, MaxCalls: 4, Timeout: time.Second, Validate: func(m runagent.Item) (json.RawMessage, error) {
		if m.Text() == `{"done":true}` {
			return json.RawMessage(m.Text()), nil
		}
		return nil, errors.New("invalid completion")
	}}
}

func TestResumeReceiptAndCompletedResultWithoutReplay(t *testing.T) {
	j := &journal{}
	d := definition()
	reads, models := 0, 0
	d.Tools = []Tool{{Schema: llm.Tool{Name: "file.read"}, ReplaySafe: true, Run: func(context.Context, rttool.Call) (string, error) { reads++; return `{"source":"A"}`, nil }}}
	r := fixtureProduction(j, fixtureModel(func(_ context.Context, req llm.Request) (runagent.Item, error) {
		models++
		if len(req.Messages) == 1 {
			return runagent.Assistant("", []rttool.Call{rttool.Call{ToolCall: llm.ToolCall{Arguments: `{}`, ID: "read-1", Name: "file.read"}}}...), nil
		}
		return runagent.Text("model", `{"done":true}`), nil
	}))
	stop := errors.New("interrupted after commit")
	j.after = func(s []runagent.Item) error {
		if len(s) == 3 {
			return stop
		}
		return nil
	}
	if _, err := r.Run(t.Context(), d); !errors.Is(err, stop) {
		t.Fatal(err)
	}
	j.after = nil
	for range 2 {
		if _, err := r.Run(t.Context(), d); err != nil {
			t.Fatal(err)
		}
	}
	if models != 2 || reads != 1 {
		t.Fatalf("models=%d reads=%d", models, reads)
	}
	d.System = "changed instruction"
	if _, err := r.Run(t.Context(), d); !errors.Is(err, ErrContract) {
		t.Fatal("replayed a changed role", err)
	}
}

func TestUnsafeToolIsNotRepeatedAfterUnknownOutcome(t *testing.T) {
	j := &journal{}
	d := definition()
	calls := 0
	d.Tools = []Tool{{Schema: llm.Tool{Name: "file.write"}, Run: func(context.Context, rttool.Call) (string, error) {
		calls++
		return "", errors.New("connection lost after write")
	}}}
	r := fixtureProduction(j, fixtureModel(func(context.Context, llm.Request) (runagent.Item, error) {
		return runagent.Assistant("", []rttool.Call{rttool.Call{ToolCall: llm.ToolCall{Arguments: `{}`, ID: "write-1", Name: "file.write"}}}...), nil
	}))
	if _, err := r.Run(t.Context(), d); err == nil {
		t.Fatal("expected interruption")
	}
	if _, err := r.Run(t.Context(), d); !errors.Is(err, ErrUncertain) {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatal(calls)
	}
}

func TestBudgetPersistsAndUnknownToolsCannotEscape(t *testing.T) {
	j := &journal{}
	d := definition()
	d.MaxAttempts = 2
	calls := 0
	r := fixtureProduction(j, fixtureModel(func(_ context.Context, req llm.Request) (runagent.Item, error) {
		calls++
		return runagent.Assistant("", []rttool.Call{rttool.Call{ToolCall: llm.ToolCall{Arguments: `{}`, ID: fmt.Sprint(calls), Name: "unapproved"}}}...), nil
	}))
	for range 2 {
		if _, err := r.Run(t.Context(), d); !errors.Is(err, ErrBudget) {
			t.Fatal(err)
		}
	}
	if calls != 2 {
		t.Fatal("restart reset the budget", calls)
	}
}

func TestFinalToolValidatedAndStored(t *testing.T) {
	j := &journal{}
	d := definition()
	d.TerminalTool = "finish_step"
	d.Tools = []Tool{{Schema: llm.Tool{Name: "finish_step"}}}
	d.Validate = func(m runagent.Item) (json.RawMessage, error) {
		if len(m.Calls()) == 1 && m.Calls()[0].Arguments == `{"ok":true}` {
			return json.RawMessage(m.Calls()[0].Arguments), nil
		}
		return nil, errors.New("invalid result")
	}
	calls := 0
	r := fixtureProduction(j, fixtureModel(func(context.Context, llm.Request) (runagent.Item, error) {
		calls++
		args := `{}`
		if calls > 1 {
			args = `{"ok":true}`
		}
		return runagent.Assistant("", []rttool.Call{rttool.Call{ToolCall: llm.ToolCall{Arguments: args, ID: fmt.Sprint(calls), Name: "finish_step"}}}...), nil
	}))
	value, err := r.Run(t.Context(), d)
	if err != nil || string(value) != `{"ok":true}` || calls != 2 {
		t.Fatal(string(value), err, calls)
	}
}

func TestSessionStagesKeepConversationAndResumeWithoutRewinding(t *testing.T) {
	j := &journal{}
	calls := 0
	r := fixtureProduction(j, fixtureModel(func(_ context.Context, request llm.Request) (runagent.Item, error) {
		calls++
		if calls == 2 && len(request.Messages) != 3 {
			t.Fatalf("second stage lost first stage: %+v", request.Messages)
		}
		return runagent.Text("model", `{"done":true}`), nil
	}))
	s := Session{ID: "correspondent", Role: "correspondent", Production: r}
	d := definition()
	d.ID = "research"
	if _, err := s.Run(t.Context(), d); err != nil {
		t.Fatal(err)
	}
	d.ID = "write"
	d.System = "Write using the research already in your history"
	if _, err := s.Run(t.Context(), d); err != nil {
		t.Fatal(err)
	}
	d.ID = "research"
	d.System = "Read, then finish"
	if _, err := s.Run(t.Context(), d); err != nil {
		t.Fatal(err)
	}
	raw, _ := j.Load(t.Context(), "session/correspondent")
	var state sessionState
	_ = json.Unmarshal(raw, &state)
	_, items, _, _ := j.log.Load(t.Context(), state.Latest)
	if calls != 2 || len(state.Stages) != 2 || len(runagent.View(items)) != 4 {
		t.Fatal(calls, string(raw))
	}
}

type rejectedCompletion struct{}

func (rejectedCompletion) Error() string { return "private internal detail" }
func (rejectedCompletion) CompletionFeedback() json.RawMessage {
	return json.RawMessage(`{"error":"bad_reference","allowed":["memory:v:0"]}`)
}
func TestCompletionCorrectionIsBoundedAndDurable(t *testing.T) {
	d := definition()
	d.MaxAttempts = 8
	d.MaxCompletionErrors = 2
	d.Thinking = llm.ThinkingDisabled
	d.Validate = func(runagent.Item) (json.RawMessage, error) { return nil, rejectedCompletion{} }
	calls := 0
	j := &journal{}
	r := fixtureProduction(j, fixtureModel(func(_ context.Context, q llm.Request) (runagent.Item, error) {
		calls++
		if q.Thinking != llm.ThinkingDisabled {
			t.Fatal("thinking lost")
		}
		if calls == 2 && q.Messages[len(q.Messages)-1].Text() != string(rejectedCompletion{}.CompletionFeedback()) {
			t.Fatal("no exact correction context")
		}
		return runagent.Text("model", `{"invalid":true}`), nil
	}))
	for range 2 {
		_, err := r.Run(t.Context(), d)
		var rejected *CompletionError
		if !errors.As(err, &rejected) || string(rejected.Feedback) != string(rejectedCompletion{}.CompletionFeedback()) {
			t.Fatal(err)
		}
	}
	if calls != 2 {
		t.Fatal("restarted/exceeded correction budget", calls)
	}
}

func TestTerminalSubmissionReservedAfterCallBudgetAndRestart(t *testing.T) {
	for _, valid := range []bool{true, false} {
		t.Run(fmt.Sprint(valid), func(t *testing.T) {
			j := &journal{}
			d := definition()
			d.MaxCalls = 1
			d.TerminalTool = "finish_step"
			reads, inferences := 0, 0
			d.Tools = []Tool{{Schema: llm.Tool{Name: "file.read"}, ReplaySafe: true, Run: func(context.Context, rttool.Call) (string, error) { reads++; return `{}`, nil }}, {Schema: llm.Tool{Name: "finish_step"}}}
			d.Validate = func(m runagent.Item) (json.RawMessage, error) {
				if valid {
					return json.RawMessage(`{"done":true}`), nil
				}
				return nil, errors.New("invalid")
			}
			r := fixtureProduction(j, fixtureModel(func(_ context.Context, req llm.Request) (runagent.Item, error) {
				inferences++
				if inferences == 1 {
					return runagent.Assistant("", []rttool.Call{rttool.Call{ToolCall: llm.ToolCall{Arguments: `{}`, ID: "read", Name: "file.read"}}}...), nil
				}
				if len(req.Tools) != 1 || req.Tools[0].Name != "finish_step" {
					t.Fatal("research still offered", req.Tools)
				}
				return runagent.Assistant("", []rttool.Call{rttool.Call{ToolCall: llm.ToolCall{Arguments: `{}`, ID: fmt.Sprint(inferences), Name: "finish_step"}}}...), nil
			}))
			for range 2 {
				result, err := r.Run(t.Context(), d)
				if valid && (err != nil || !json.Valid(result)) || !valid && !errors.Is(err, ErrBudget) {
					t.Fatal(string(result), err)
				}
			}
			if reads != 1 || valid && inferences != 2 || !valid && inferences != 3 {
				t.Fatal(reads, inferences)
			}
		})
	}
}

type fixtureModel func(context.Context, llm.Request) (runagent.Item, error)

func (f fixtureModel) Complete(ctx context.Context, q llm.Request, _ llm.StreamSink) (llm.Response, error) {
	v, e := f(ctx, q)
	return llm.Response{Message: v.Message}, e
}

type traceLog struct {
	*runagent.MemoryLog
	j *journal
}

func (l traceLog) Commit(ctx context.Context, lease job.Lease, id string, b []runagent.Item, cp runagent.Checkpoint) error {
	if e := l.MemoryLog.Commit(ctx, lease, id, b, cp); e != nil {
		return e
	}
	if l.j.after != nil {
		_, items, _, _ := l.Load(ctx, id)
		return l.j.after(runagent.View(items))
	}
	return nil
}
func fixtureProduction(j *journal, m llm.Provider) Production {
	l := traceLog{&j.log, j}
	r := runtimetest.New(m, l)
	return Production{Entry: r.Run, Log: l, Records: j}
}

// An external turn sees the delivery contract from its first request, so the
// notice must precede it there and stay out of the built-in opening prompt.
func TestDeliveryNoticePrecedesExternalContract(t *testing.T) {
	d := definition()
	d.FinalInstruction, d.DeliveryNotice = "submit now", "after the work"
	for runtime, want := range map[string]string{"codex": "after the work\nsubmit now", "": "Read, then finish"} {
		var base runagent.Agent
		base.Model.Runtime = runtime
		a, err := Blueprint(base, d)
		if err != nil {
			t.Fatal(err)
		}
		if got := a.Prompts[len(a.Prompts)-1].Body; got != want {
			t.Errorf("runtime %q: opening ends with %q", runtime, got)
		}
		final := a.Output.Final.Prompts
		if got := final[len(final)-1].Body; got != "submit now" {
			t.Errorf("runtime %q: final instruction %q", runtime, got)
		}
	}
}
