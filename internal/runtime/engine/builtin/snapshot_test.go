package builtin

import (
	"context"
	"strings"
	"testing"

	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/hook"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/runtime/llm/llmtest"
	"github.com/dearsprout/sprout/internal/runtime/prompt"
	"github.com/dearsprout/sprout/internal/runtime/tool"
)

func TestResumePinsStaticAndCompactsCommittedReceipts(t *testing.T) {
	script := &llmtest.Script{Replies: []llmtest.Reply{
		{Response: llm.Response{Message: llm.Assistant("", llm.ToolCall{Name: "file.read", ID: "c", Arguments: "{}"})}},
		{Response: llm.Response{Message: llm.Assistant("done")}},
	}}
	models, err := llm.NewClient(map[string]llm.ProviderRegistration{"p": {Models: []llm.ModelSpec{{Name: "m", ContextWindow: 3000}}, Provider: script}})
	if err != nil {
		t.Fatal(err)
	}
	log := &agent.MemoryLog{}
	reg := tool.NewRegistry()
	err = reg.Register(tool.Definition{Tool: llm.Tool{Name: "file.read", Parameters: []byte("{}")}, Version: "1", Annotations: tool.Annotations{ReadOnly: true}, Handler: func(context.Context, tool.Action) (tool.Result, error) {
		return tool.Result{Text: strings.Repeat("x", 12000)}, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	tail := "old"
	a := agent.Agent{ID: "test", Model: agent.Model{Ref: "p/m"}, Prompts: []prompt.Block{{Body: "fixed"}}, Dynamic: []prompt.Dynamic{func(context.Context, prompt.RenderInput) (string, error) { return tail, nil }}, Tools: []string{"file.read"}, Registry: reg,
		Budget: agent.Budget{MaxSteps: 2, MaxToolCalls: 1}, Context: agent.ContextPolicy{CompactAt: 0.8}, Compact: []agent.Compactor{ClearOldToolResults(0)},
		Hooks: []hook.Hook{{Event: hook.PreToolUse, Handler: func(context.Context, hook.Payload) (hook.Decision, error) {
			return hook.Decision{Verdict: hook.Wait, Ref: "c"}, nil
		}}},
		Authorize: []tool.Authorizer{func(context.Context, tool.Action) (hook.Decision, error) {
			return hook.Decision{Verdict: hook.Allow}, nil
		}}}
	run := func() (agent.RunResult, error) {
		return NewRunner(Deps{LLM: models, Log: log}).Run(t.Context(), &a, agent.RunInput{RunID: "job", Input: []agent.Item{agent.Text("user", "question")}}, nil)
	}
	res, err := run()
	if err != nil || res.Wait == nil {
		t.Fatal(res.Status, err)
	}
	a.Hooks = nil
	a.Prompts[0].Body = "modified"
	tail = "new"
	res, err = run()
	if err != nil || res.Status != "completed" || len(script.Requests) != 2 {
		t.Fatal(res.Status, err)
	}
	q := script.Requests[1]
	if q.System != "fixed" || len(q.Messages) != 4 || q.Messages[2].Text() != "[omitted]" || q.Messages[3].Text() != "new" || len(q.CacheBreakpoints) != 1 || q.CacheBreakpoints[0] != 2 {
		t.Fatal("incorrect restored context", q.System, len(q.Messages), q.CacheBreakpoints)
	}
	_, items, _, err := log.Load(t.Context(), "job")
	if err != nil {
		t.Fatal(err)
	}
	for i, v := range items {
		if len(v.Replaces) == 1 && v.Replaces[0] < v.Seq && len(items[v.Replaces[0]-1].Text()) == 12000 && items[i+1].Event != nil && items[i+1].Event.Kind == "step_started" {
			return
		}
	}
	t.Fatal("expected a replacement between the receipt and next inference")
}
