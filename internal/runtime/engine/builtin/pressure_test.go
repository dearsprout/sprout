package builtin

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/runtime/llm/llmtest"
)

func pressureRun(t *testing.T, window int, provider *llmtest.Script, items ...agent.Item) *execution {
	t.Helper()
	models, err := llm.NewClient(map[string]llm.ProviderRegistration{"p": {Models: []llm.ModelSpec{{Name: "m", ContextWindow: window}}, Provider: provider}})
	if err != nil {
		t.Fatal(err)
	}
	a := &agent.Agent{Context: agent.ContextPolicy{CompactAt: .5, KeepRecent: 1}, Compact: WindowCompactors(func(context.Context) string { return "summarize" })}
	x := &execution{r: NewRunner(Deps{LLM: provider, Models: models}), a: a, log: &agent.MemoryLog{}, in: agent.RunInput{RunID: "pressure"}, cp: agent.Checkpoint{Model: "p/m"}}
	if err = x.commit(t.Context(), items...); err != nil {
		t.Fatal(err)
	}
	return x
}

func pressureAt(t *testing.T, x *execution, estimated int) []agent.Item {
	t.Helper()
	raw, _ := json.Marshal(agent.View(x.items))
	x.overhead = estimated*3 - len(raw)
	if x.overhead < 0 {
		t.Fatal("fixture too large")
	}
	if err := x.compact(t.Context()); err != nil {
		t.Fatal(err)
	}
	return agent.View(x.items)
}

func TestWindowPressureStages(t *testing.T) {
	script := &llmtest.Script{}
	large := strings.Repeat("x", 6000)
	old := agent.Assistant("answer").WithReasoning("thinking")
	retained := agent.ToolResult("keep", 1, "", large)
	retained.Retain = true
	for _, window := range []int{0, 1_000_000, 32_000} {
		x := pressureRun(t, window, script, old, agent.ToolResult("first", 1, "", large), agent.ToolResult("unique", 1, "", "unique"+large), retained, agent.Assistant("recent"), agent.ToolResult("new", 2, "", large))
		if window != 32000 {
			if got := pressureAt(t, x, 175000); got[1].Text() != large || len(got[0].Parts) != 2 {
				t.Fatal("early cleanup")
			}
			continue
		}
		if got := pressureAt(t, x, 15999); got[1].Text() != large || len(got[0].Parts) != 2 {
			t.Fatal("below half")
		}
		got := pressureAt(t, x, 16000)
		if got[1].Text() != "[duplicate]" || len(got[0].Parts) != 1 || got[2].Text() != "unique"+large {
			t.Fatal("half")
		}
		if got = pressureAt(t, x, 22399); got[2].Text() != "unique"+large {
			t.Fatal("before excerpt")
		}
		got = pressureAt(t, x, 22400)
		if len(got[2].Text()) >= 6000 || got[3].Text() != large || got[5].Text() != large {
			t.Fatal("excerpt or protected items")
		}
	}
	if len(script.Requests) != 0 {
		t.Fatal("local stage spent tokens")
	}
}

func TestSummaryPressure(t *testing.T) {
	for _, tc := range []struct {
		name, reply string
		err         error
	}{
		{"ok", `["alpha","beta","gamma"]`, nil}, {"invalid", "bad", nil}, {"partial", `["one"]`, nil}, {"failure", "", errors.New("unavailable")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			script := &llmtest.Script{Replies: []llmtest.Reply{{Response: llm.Response{Message: llm.Assistant(tc.reply), Usage: llm.Usage{InputTokens: 7}}, Err: tc.err}}}
			large := strings.Repeat("q", 3000)
			x := pressureRun(t, 32000, script, agent.Text("user", "original"), agent.ToolResult("a", 1, "", "a"+large), agent.ToolResult("b", 1, "", "b"+large), agent.ToolResult("c", 1, "", "c"+large), agent.Assistant("latest"))
			pressureAt(t, x, 27199)
			if len(script.Requests) > 0 {
				t.Fatal("premature summary")
			}
			got := pressureAt(t, x, 27200)
			if len(script.Requests) != 1 || script.Requests[0].Model != "p/m" || script.Requests[0].ToolChoice.Mode != "none" || got[0].Text() != "original" || got[1].CallID() != "a" {
				t.Fatal("summary request")
			}
			if tc.name == "ok" {
				if got[1].Text() != "alpha" || !got[1].Quoted || x.cp.Usage.InputTokens != 7 {
					t.Fatal("summary not committed")
				}
			} else if got[1].Text() != "a"+large {
				t.Fatal("lost original")
			}
			pressureAt(t, x, 30000)
			if len(script.Requests) != 1 {
				t.Fatal("repeated summary")
			}
		})
	}
}
