package builtin

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/hook"
	"github.com/dearsprout/sprout/internal/runtime/job"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/runtime/llm/llmtest"
	"github.com/dearsprout/sprout/internal/runtime/tool"
)

func TestInferredTerminalNameCannotCompleteRun(t *testing.T) {
	script := &llmtest.Script{Replies: []llmtest.Reply{
		{Response: llm.Response{Message: llm.Assistant("", llm.ToolCall{ID: "early", Name: "task.finish", NameInferred: true, Arguments: "{}"})}},
		{Response: llm.Response{Message: llm.Assistant("done")}},
	}}
	a := agent.Agent{
		ID: "test", Model: agent.Model{Ref: "p/m"}, Registry: tool.NewRegistry(),
		Budget: agent.Budget{MaxSteps: 2, MaxToolCalls: 1},
		Output: &agent.OutputSpec{TerminalTool: "task.finish"},
	}
	result, err := NewRunner(Deps{LLM: script, Log: &agent.MemoryLog{}}).Run(t.Context(), &a, agent.RunInput{RunID: "job"}, nil)
	if err != nil || len(script.Requests) != 2 || len(result.Final) != 1 || result.Final[0].Text() != "done" {
		t.Fatalf("requests=%d result=%+v err=%v", len(script.Requests), result, err)
	}
}

type provider func(context.Context, llm.Request, llm.StreamSink) (llm.Response, error)

func (f provider) Complete(ctx context.Context, q llm.Request, s llm.StreamSink) (llm.Response, error) {
	return f(ctx, q, s)
}

func TestRunRestoresPendingAndGatesOutput(t *testing.T) {
	for _, deny := range []bool{true, false} {
		waiting, reviewed := true, false
		var emitted string
		var n int
		a := agent.Agent{ID: "test", Model: agent.Model{Ref: "p/m"}, Budget: agent.Budget{MaxSteps: 2, MaxToolCalls: 1}, ReviewOutput: []agent.OutputReviewer{func(context.Context, agent.OutputReview) (hook.Decision, error) {
			reviewed = true
			if deny {
				return hook.Decision{Verdict: hook.Deny}, nil
			}
			return hook.Decision{Verdict: hook.Allow}, nil
		}}}
		reg := tool.NewRegistry()
		a.Tools = []string{"file.read"}
		a.Hooks = []hook.Hook{{Event: hook.PreToolUse, Handler: func(context.Context, hook.Payload) (hook.Decision, error) {
			if waiting {
				return hook.Decision{Verdict: hook.Wait, Ref: "review"}, nil
			}
			return hook.Decision{Verdict: hook.Next}, nil
		}}}
		a.Authorize = []tool.Authorizer{func(context.Context, tool.Action) (hook.Decision, error) {
			return hook.Decision{Verdict: hook.Allow}, nil
		}}
		if err := reg.Register(tool.Definition{Tool: llm.Tool{Name: "file.read", Parameters: []byte("{}")}, Version: "1", Annotations: tool.Annotations{ReadOnly: true}, Handler: func(context.Context, tool.Action) (tool.Result, error) { n++; return tool.Result{Text: "receipt"}, nil }}); err != nil {
			t.Fatal(err)
		}
		log := &agent.MemoryLog{}
		if err := log.Commit(t.Context(), job.Lease{}, "job", []agent.Item{{Seq: 1, Message: llm.Assistant("", llm.ToolCall{ID: "1", Name: "file.read", Arguments: "{}"})}}, agent.Checkpoint{ItemSeq: 1, Pending: []llm.ToolCall{{ID: "1", Name: "file.read", Arguments: "{}"}}, Versions: map[string]string{"file.read": "1"}}); err != nil {
			t.Fatal(err)
		}
		model := provider(func(ctx context.Context, q llm.Request, s llm.StreamSink) (llm.Response, error) {
			if n != 1 || len(q.Messages) != 2 {
				t.Fatal("missing receipt")
			}
			for _, v := range []string{"one", "two"} {
				if err := s.Send(llm.StreamEvent{Kind: llm.TextDelta, Text: v}); err != nil {
					t.Fatal(err)
				}
			}
			return llm.Response{Message: llm.Text("assistant", "onetwo")}, nil
		})
		run := func() (agent.RunResult, error) {
			return NewRunner(Deps{LLM: model, Log: log, Tools: tool.NewExecutor(reg, nil)}).Run(t.Context(), &a, agent.RunInput{RunID: "job"}, func(e agent.Event) error {
				if e.Kind == agent.TextDelta {
					if !reviewed {
						t.Fatal("premature release")
					}
					emitted += e.Text + "."
				}
				return nil
			})
		}
		res, err := run()
		if err != nil || res.Status != "waiting" || reviewed {
			t.Fatal(res, err)
		}
		waiting = false
		res, err = run()
		if deny && (!errors.Is(err, agent.ErrReview) || emitted != "") || !deny && (err != nil || emitted != "one.two." || res.Status != "completed") {
			t.Fatal(res, err, emitted)
		}
	}
}

type interruptInbox struct{ ready chan struct{} }

func (i interruptInbox) WaitForInput(ctx context.Context, after int64) bool {
	if after > 0 {
		return false
	}
	select {
	case <-ctx.Done():
		return false
	case <-i.ready:
		return true
	}
}

func (i interruptInbox) Since(ctx context.Context, id string, after int64) ([]agent.Item, int64, error) {
	select {
	case <-i.ready:
		if after == 0 {
			return []agent.Item{agent.Text("user", "new direction")}, 1, nil
		}
	default:
	}
	return nil, after, nil
}

func TestInterruptPrivateInference(t *testing.T) {
	inbox := interruptInbox{make(chan struct{})}
	a := agent.Agent{ID: "test", Model: agent.Model{Ref: "p/m"}, Registry: tool.NewRegistry(), Sources: []agent.Inbox{inbox}, Budget: agent.Budget{MaxSteps: 3}}
	calls := 0
	model := provider(func(ctx context.Context, q llm.Request, _ llm.StreamSink) (llm.Response, error) {
		calls++
		if calls == 1 {
			close(inbox.ready)
			select {
			case <-ctx.Done():
			case <-time.After(2 * time.Second):
				t.Fatal("inference did not stop")
			}
			return llm.Response{Message: llm.Assistant("obsolete")}, nil
		}
		if len(q.Messages) == 0 || q.Messages[len(q.Messages)-1].Text() != "new direction" {
			t.Fatal(q.Messages)
		}
		return llm.Response{Message: llm.Assistant("updated")}, nil
	})
	result, err := NewRunner(Deps{LLM: model, Log: &agent.MemoryLog{}}).Run(t.Context(), &a, agent.RunInput{RunID: "job"}, nil)
	if err != nil || calls != 2 || len(result.Final) != 1 || result.Final[0].Text() != "updated" {
		t.Fatal(calls, result, err)
	}
}
