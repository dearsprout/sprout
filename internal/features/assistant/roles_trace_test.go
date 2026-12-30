package assistant

import (
	"context"
	"encoding/json"
	catalog "github.com/dearsprout/sprout/internal/bootstrap/roles"
	toolspkg "github.com/dearsprout/sprout/internal/bootstrap/tools"
	"github.com/dearsprout/sprout/internal/capabilities/browser"
	webcap "github.com/dearsprout/sprout/internal/capabilities/web"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	promptdata "github.com/dearsprout/sprout/internal/features/prompts/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/agent/observation"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/runtime/llm/llmtest"
	permissions "github.com/dearsprout/sprout/internal/security/review/permission"
	"github.com/dearsprout/sprout/internal/shared/publicweb"
	"strings"
	"testing"
)

func replies(msgs ...llm.Message) *llmtest.Script {
	script := &llmtest.Script{}
	for _, m := range msgs {
		script.Replies = append(script.Replies, llmtest.Reply{Response: llm.Response{Message: m}})
	}
	return script
}
func roleRuntime(store interface {
	Store
	toolspkg.Store
}, script *llmtest.Script) *Runtime {
	return fixtureRuntime(store, script, nil, nil, toolspkg.New(store, nil, nil, nil, nil, nil), testAuthorizer(store))
}
func traceWork(kind string) workdata.Work {
	return workdata.Work{Submission: workdata.Submission{ID: "w", SessionID: "s", Kind: kind, Text: "request"}}
}
func traceExecute(t *testing.T, r *Runtime, w workdata.Work, m *llmtest.Script, n int) {
	t.Helper()
	if err := r.execute(t.Context(), w); err != nil {
		t.Fatal(err)
	}
	if len(m.Requests) != n {
		t.Fatalf("got %d requests, want %d", len(m.Requests), n)
	}
	for _, q := range m.Requests {
		if q.System == "" || len(q.Messages) == 0 {
			t.Fatal("missing declaration or input")
		}
		for i := 1; i < len(q.Tools); i++ {
			if q.Tools[i-1].Name >= q.Tools[i].Name {
				t.Fatal("tools out of order")
			}
		}
	}
}
func TestBlueprintTraces(t *testing.T) {
	for _, name := range []string{"chat", "side_chat", "scheduled", "goal", "subagent", "research"} {
		t.Run(name, func(t *testing.T) {
			store := &workStore{}
			w := traceWork("chat")
			response := "finished"
			switch name {
			case "side_chat":
				w.SessionKind = chatdata.SessionSideChat
			case "scheduled":
				w.Scheduled = true
			case "goal":
				w.GoalCategory = "career"
			case "subagent":
				w.Kind = name
			case "research":
				w.Kind = name
				response = `{"deliver":true,"text":"finished","reason":"new evidence"}`
			}
			if catalog.Key(w) != name {
				t.Fatal(catalog.Key(w))
			}
			m := replies(llm.Assistant(response))
			traceExecute(t, roleRuntime(store, m), w, m, 1)
			if store.result != "finished" {
				t.Fatal(store.result, store.failure)
			}
		})
	}
	t.Run("onboarding", func(t *testing.T) {
		s := &onboardingFixture{}
		w := traceWork("chat")
		w.OnboardingPhase = "welcome"
		w.Text = "{}"
		m := replies(llm.Assistant(`{"messages":["Hello"]}`))
		traceExecute(t, roleRuntime(s, m), w, m, 1)
		if len(s.bubbles) != 1 || s.bubbles[0] != "Hello" || len(m.Requests[0].Tools) > 0 {
			t.Fatal(s.bubbles, s.failure)
		}
	})
	t.Run("app_task", func(t *testing.T) {
		s := &taskTrace{}
		const url = "https://example.com/fixture"
		m := replies(
			llm.Assistant("", llm.ToolCall{ID: "find", Name: "browser.search", Arguments: `{"primary_query":{"query":"example","language_code":"en"}}`}),
			llm.Assistant("", llm.ToolCall{ID: "open", Name: "browser.open", Arguments: `{"url_id":"https://example.com/fixture"}`}),
			llm.Assistant(`{"args":{"answer":42}}`))
		search := webcap.SearchFunc(func(context.Context, webcap.Query) (webcap.Response, error) {
			return webcap.Response{Provider: "fixture", Results: []webcap.Result{{Title: "fixture", URL: url}}}, nil
		})
		reg := toolspkg.New(s, nil, search, nil, nil, nil, toolspkg.WithPublicReader(func(context.Context, string) (publicweb.Page, error) {
			return publicweb.Page{Status: "success", URL: url, Complete: true, Paragraphs: []publicweb.Paragraph{{Index: 1, Text: "fixture content"}}}, nil
		}))
		r := fixtureRuntime(s, m, nil, nil, reg, testAuthorizer(s))
		r.SetSearcher(search)
		traceExecute(t, r, traceWork("app_task"), m, 3)
		for i, want := range []string{url, "fixture content"} {
			messages := m.Requests[i+1].Messages
			if !strings.Contains(messages[len(messages)-1].Text(), want) {
				t.Fatalf("app tool result: %v", messages[len(messages)-1].Text())
			}
		}
		if len(m.Requests[0].Tools) != 2 {
			t.Fatalf("app tools: %v", m.Requests[0].Tools)
		}
		for _, spec := range m.Requests[0].Tools {
			if spec.Name != "browser.open" && spec.Name != "browser.search" {
				t.Fatal(spec.Name)
			}
		}
		if s.result != `{"answer":42}` {
			t.Fatal(s.result, s.failure)
		}
	})
	t.Run("public_research", func(t *testing.T) {
		s := &scheduledResearchFixture{}
		const url = "https://example.com/fixture"
		m := replies(llm.Assistant("", llm.ToolCall{ID: "read", Name: "browser.open", Arguments: `{"url_id":"https://example.com/fixture"}`}), llm.Assistant("evidence "+url), llm.Assistant(`{"deliver":true,"reason":"verified","text":"finished"}`))
		search := webcap.SearchFunc(func(context.Context, webcap.Query) (webcap.Response, error) {
			return webcap.Response{Provider: "fixture"}, nil
		})
		reg := toolspkg.New(s, nil, search, nil, nil, nil, toolspkg.WithPublicReader(func(context.Context, string) (publicweb.Page, error) {
			return publicweb.Page{Status: "success", URL: url, Complete: true, Paragraphs: []publicweb.Paragraph{{Index: 1, Text: "evidence"}}}, nil
		}))
		r := fixtureRuntime(s, m, nil, nil, reg, testAuthorizer(s))
		r.SetSearcher(search)
		w := traceWork("research")
		w.Scheduled = true
		w.ScheduledPublicResearch = true
		w.Text = "Check " + url
		traceExecute(t, r, w, m, 3)
		if len(m.Requests[0].Tools) != 4 || len(m.Requests[2].Tools) != 0 || s.result != "finished" {
			t.Fatal(s.failure, s.result)
		}
	})
}

type taskTrace struct{ workStore }

func (s *taskTrace) DynamicAppTaskMessage(context.Context, workdata.Work) (string, error) {
	return "task", nil
}
func (s *taskTrace) CompleteDynamicAppTask(_ context.Context, _ workdata.Work, args json.RawMessage) error {
	s.result = string(args)
	return nil
}
func (s *taskTrace) FailDynamicAppTask(_ context.Context, _ workdata.Work, code string) error {
	s.failure = code
	return nil
}

func TestObservationTraces(t *testing.T) {
	for _, name := range []string{"proactivity", "activity", "title", "voice-summary"} {
		t.Run(name, func(t *testing.T) {
			m := replies(llm.Assistant("", llm.ToolCall{Name: "proposal", ID: "p", Arguments: "{}"}))
			r := roleRuntime(&workStore{}, m)
			out, err := r.observe(t.Context(), name, observation.Task{Model: "test", Prompt: "observe", Input: []agent.Item{agent.Text("user", "observe")}, Proposals: []llm.Tool{{Name: "proposal"}}})
			if err != nil || len(m.Requests) != 1 || len(out.Message.Calls()) != 1 {
				t.Fatal(out, err)
			}
		})
	}
}
func TestFinalPolicyTraces(t *testing.T) {
	t.Run("budget", func(t *testing.T) {
		s := &workStore{}
		w := traceWork("chat")
		w.Resume = runFixture{Rounds: 8, Messages: []agent.Item{agent.Text("user", "evidence")}}.view()
		m := replies(llm.Assistant("summary"))
		traceExecute(t, roleRuntime(s, m), w, m, 1)
		if s.result != "summary" || len(m.Requests[0].Tools) > 0 || !strings.Contains(m.Requests[0].System, strings.TrimSpace(promptdata.Block("session/budget-summary"))) {
			t.Fatal(s.result, s.failure)
		}
	})
	t.Run("browser", func(t *testing.T) {
		s := &workStore{}
		m := replies(llm.Assistant("not a report"), llm.Assistant("", llm.ToolCall{ID: "r", Name: "browser.report", Arguments: `{"status":"blocked","reason":"site_error","summary":"blocked"}`}))
		traceExecute(t, roleRuntime(s, m), browserWork(t, browserCheckpoint(false)), m, 2)
		if q := m.Requests[1]; len(q.Tools) != 1 || q.Tools[0].Name != "browser.report" || s.last.BrowserReport == nil {
			t.Fatal(s.failure, q.Tools)
		}
	})
	t.Run("publication", func(t *testing.T) {
		s := &delegationPublicationStore{parentText: "request"}
		w := traceWork("chat")
		w.SessionID = "fork"
		w.DelegationContinuation = true
		w.ParentID = "parent"
		m := replies(llm.Assistant("invalid"), llm.Assistant(`{"action":"send","text":"本次未能完成核对。"}`))
		traceExecute(t, roleRuntime(s, m), w, m, 2)
		if len(m.Requests[1].Tools) > 0 || s.result != "本次未能完成核对。" || len(s.events) != 0 {
			t.Fatal(s.result, s.failure)
		}
	})
	t.Run("join", func(t *testing.T) {
		s := &packageIndependentCoordinatorStore{}
		w := traceWork("subagent")
		w.DelegationDepth = 1
		w.DelegationRecipientID = "parent"
		w.Resume = runFixture{Join: true, Messages: []agent.Item{agent.Text("user", "task")}}.view()
		m := replies(llm.Assistant("synthesis"))
		traceExecute(t, roleRuntime(s, m), w, m, 1)
		q := m.Requests[0]
		if len(q.Messages) < 1 || s.result != "synthesis" || len(q.Tools) > 0 || !strings.Contains(q.Messages[len(q.Messages)-1].Text(), "done") || !strings.Contains(q.System, coordinatorSynthesisInstructions(t.Context())) {
			t.Fatal(s.failure, s.result, q.Messages)
		}
	})
}

type approvalTrace struct {
	workStore
	checks int
}

func (s *approvalTrace) PrepareDispatch(context.Context, workdata.Work, permissions.Action, agent.Checkpoint) (permissions.Authorization, error) {
	s.checks++
	if s.checks == 1 {
		return permissions.Authorization{Result: permissions.AskUser}, nil
	}
	return permissions.Authorization{Result: permissions.Allow}, nil
}
func TestApprovalWaitResumeTrace(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	f := &browserOutcomeFixture{}
	manager := browser.New(ctx, f, f)
	defer func() { cancel(); manager.Wait() }()
	if _, err := manager.OpenApproved(ctx, "s", "w", "window", "", outcomeBrowserAddress, outcomeBrowserAddress); err != nil {
		t.Fatal(err)
	}
	s := &approvalTrace{}
	m := replies(llm.Assistant("", llm.ToolCall{ID: "click", Name: "browser.act", Arguments: `{"tab":"t1","intent":"Test operation","actions":[{"ref":"remaining","kind":"click"}]}`}), llm.Assistant("", llm.ToolCall{ID: "r", Name: "browser.report", Arguments: `{"status":"blocked","reason":"site_error","summary":"interrupted"}`}))
	r := fixtureRuntime(s, m, nil, nil, toolspkg.New(s, nil, nil, nil, manager, nil), s)
	w := traceWork("subagent")
	w.DelegationRole = workdata.DelegationBrowser
	traceExecute(t, r, w, m, 1)
	if s.checks != 1 || len(f.clicked) != 0 || len(s.last.Pending) != 1 {
		t.Fatal(s.checks, f.clicked, s.failure)
	}
	w.Resume = s.last.view()
	traceExecute(t, r, w, m, 2)
	if s.checks != 2 || len(f.clicked) != 1 || s.last.BrowserReport == nil {
		t.Fatal(s.checks, f.clicked, s.failure)
	}
}
