package assistant

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	inference "github.com/dearsprout/sprout/internal/adapters/model"
	toolspkg "github.com/dearsprout/sprout/internal/bootstrap/tools"
	"github.com/dearsprout/sprout/internal/capabilities/web"
	"github.com/dearsprout/sprout/internal/features/tool/discovery"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/job"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
	"github.com/dearsprout/sprout/internal/shared/toolresult"
)

func TestNamespaceLoadDoesNotDispatchGuessedWireCallInSameReply(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch requests.Add(1) {
		case 1:
			packageIndependentReply(w, []rttool.Call{
				{ToolCall: llm.ToolCall{ID: "load", Name: "tool__load", Arguments: `{"paths":["cron"]}`}},
				{ToolCall: llm.ToolCall{ID: "early", Name: "cron__create", Arguments: `{"title":"Reading","summary":"","body":"one reminder","delay_seconds":60}`}},
				{ToolCall: llm.ToolCall{ID: "dotted", Name: "cron.create", Arguments: `{"title":"Reading","summary":"","body":"one reminder","delay_seconds":60}`}},
			})
		case 2:
			packageIndependentReply(w, []rttool.Call{
				{ToolCall: llm.ToolCall{ID: "c1", Name: "cron__create", Arguments: `{"title":"Reading","summary":"","body":"one reminder","delay_seconds":60}`}},
			})
		default:
			packageIndependentReply(w, nil)
		}
	}))
	defer server.Close()
	store := &workStore{}
	r := newTestRuntime(store, inference.Config{Endpoint: server.URL, Model: "fixture"}, nil, nil, nil, nil)
	if err := r.execute(t.Context(), traceWork("chat")); err != nil {
		t.Fatal(err)
	}
	if requests.Load() != 3 || store.failure != "" || len(store.confirmed) != 1 || store.result != "finished" {
		t.Fatalf("requests=%d confirmed=%d failure=%q result=%q", requests.Load(), len(store.confirmed), store.failure, store.result)
	}
	var canonical, rejected, dottedRejected bool
	for _, item := range store.last.Messages {
		for _, call := range item.Calls() {
			if call.ID == "early" {
				canonical = call.Name == "cron.create"
			}
		}
		if item.CallID() == "dotted" {
			dottedRejected = item.ToolOutcome == toolresult.ToolNotDispatched && strings.Contains(item.Text(), "本次未声明")
		}
		if item.CallID() == "early" {
			rejected = item.ToolOutcome == toolresult.ToolNotDispatched && strings.Contains(item.Text(), "本次未声明")
		}
	}
	if !canonical || !rejected || !dottedRejected {
		t.Fatalf("early call canonical=%v not_dispatched=%v dotted=%v", canonical, rejected, dottedRejected)
	}
}

func TestDeferredToolLoadPersistsAcrossRuntimeRestart(t *testing.T) {
	store := &workStore{}
	work := workdata.Work{Submission: workdata.Submission{ID: "namespace-work", SessionID: "namespace-session", Kind: "chat", Text: "Set a reminder"}}
	r := newTestRuntime(store, inference.Config{}, nil, nil, nil, nil)
	cp, err := r.prepare(t.Context(), work)
	if err != nil {
		t.Fatal(err)
	}
	call := rttool.Call{ToolCall: llm.ToolCall{Arguments: `{"paths":["cron"]}`, ID: "load-1", Name: discovery.LoadToolNamespace}, Step: 1}
	cp.Pending = []rttool.Call{call}
	cp.Messages = append(cp.Messages, runagent.Assistant("", []rttool.Call{call}...))
	if err := r.executeTool(t.Context(), work, &cp); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(store.last.LoadedNamespaces, []string{"cron"}) {
		t.Fatalf("not checkpointed: %+v", store.last)
	}
	work.Resume, _ = fixtureValue(store.last)
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var body struct {
			Tools []struct {
				Function llm.Tool `json:"function"`
			} `json:"tools"`
		}
		if err := decodeModelFixture(req.Body, &body); err != nil {
			t.Error(err)
		}
		names := []string{}
		for _, item := range body.Tools {
			names = append(names, item.Function.Name)
		}
		if !slices.Contains(names, "cron.create") || !slices.Contains(names, discovery.LoadToolNamespace) || slices.Contains(names, "artifact.write") {
			t.Errorf("restored schemas: %v", names)
		}
		fmt.Fprint(w, `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"Ready"}}]}`)
	}))
	defer provider.Close()
	restored := newTestRuntime(store, inference.Config{Endpoint: provider.URL, Model: "fake"}, nil, nil, nil, nil)
	if err := restored.execute(t.Context(), work); err != nil {
		t.Fatal(err)
	}
	if store.failure != "" || store.result != "Ready" {
		t.Fatalf("result %q %q", store.result, store.failure)
	}
	// The same registry never carries another work's loaded schemas.
	other := work
	other.Resume = nil
	other.ID = "other-work"
	fresh, err := restored.prepare(t.Context(), other)
	if err != nil || len(fresh.LoadedNamespaces) != 0 {
		t.Fatalf("cross-work state: %+v %v", fresh, err)
	}
}

func TestConversationCheckpointRejectsOldEagerTools(t *testing.T) {
	store := &workStore{}
	r := newTestRuntime(store, inference.Config{}, nil, nil, nil, nil)
	old := runFixture{Version: 1, System: "saved instructions", Messages: []runagent.Item{runagent.Text("user", "old work")}}
	raw, _ := json.Marshal(old)
	if _, err := r.prepare(t.Context(), workdata.Work{Submission: workdata.Submission{Kind: "chat"}, Work: job.Work[workdata.Resume]{Resume: &workdata.Resume{Records: map[string]json.RawMessage{"conversation": raw}}}}); err == nil {
		t.Fatal("old eager conversation resumed")
	}
}

func replyLoadNamespaces(w http.ResponseWriter, paths ...string) {
	raw, _ := json.Marshal(map[string][]string{"paths": paths})
	packageIndependentReply(w, []rttool.Call{{ToolCall: llm.ToolCall{ID: "load-" + paths[0], Name: "tool__load", Arguments: string(raw)}}})
}

func TestChatResidentSkillsAndUndeclaredNamespaceRecovery(t *testing.T) {
	catalogue, _ := skillFixture(t)
	store := &workStore{}
	search := web.SearchFunc(func(context.Context, web.Query) (web.Response, error) {
		t.Error("dispatched a wrapped or undeclared search")
		return web.Response{}, nil
	})
	const reminder = `{"title":"晚间提醒","summary":"每天下午六点","body":"该出发了","expression":"0 18 * * *","zone":"Asia/Shanghai"}`
	m := replies(
		llm.Assistant("",
			llm.ToolCall{ID: "direct", Name: "skill.open", Arguments: `{"id":"sprout-research"}`},
			llm.ToolCall{ID: "skill", Name: "skill", Arguments: `{"name":"skill.open","arguments":"{\"id\":\"sprout-research\"}"}`},
			llm.ToolCall{ID: "browser", Name: "browser", Arguments: `{"name":"browser.search","arguments":{"query":"sprout"}}`},
			llm.ToolCall{ID: "sibling", Name: "browser.search", Arguments: `{"query":"sprout"}`},
			llm.ToolCall{ID: "foreign", Name: "skill", Arguments: `{"name":"cron.create"}`},
			llm.ToolCall{ID: "guess", Name: "cron.create", Arguments: reminder},
			llm.ToolCall{ID: "guess-2", Name: "cron.create", Arguments: reminder}),
		llm.Assistant("", llm.ToolCall{ID: "c1", Name: "cron.create", Arguments: reminder}),
		llm.Assistant("已设置。"))
	r := fixtureRuntime(store, m, catalogue, nil, toolspkg.New(store, catalogue, search, nil, nil, nil), testAuthorizer(store))
	traceExecute(t, r, traceWork("chat"), m, 3)
	for i, q := range m.Requests {
		for _, name := range []string{"skill.open", "skill.read", "browser.search", "cron.create", "cron.list"} {
			has := slices.ContainsFunc(q.Tools, func(spec llm.Tool) bool { return spec.Name == name })
			if has != (i > 0 || strings.HasPrefix(name, "skill.")) {
				t.Errorf("request %d tool %s declared=%v", i, name, has)
			}
		}
	}
	got := map[string]runagent.Item{}
	for _, it := range store.last.Messages {
		if it.Role == "tool" {
			got[it.CallID()] = it
		}
	}
	if got["direct"].ToolOutcome != toolresult.ToolCompleted || !got["direct"].TrustedInstruction || len(store.confirmed) != 1 || store.confirmed[0].Text != "该出发了" {
		t.Fatalf("open=%s trusted=%v retry=%q effects=%d failure=%q", got["direct"].ToolOutcome, got["direct"].TrustedInstruction, got["c1"].Text(), len(store.confirmed), store.failure)
	}
	for id, name := range map[string]string{"skill": "skill.open", "browser": "browser.search", "sibling": "browser.search", "guess": "cron.create", "guess-2": "cron.create"} {
		it := got[id]
		if it.ToolOutcome != toolresult.ToolNotDispatched || it.TrustedInstruction || it.LoadedNamespace != strings.SplitN(name, ".", 2)[0] || !strings.Contains(it.Text(), "已加载，按参数重新调用") || !strings.Contains(it.Text(), name) || !strings.Contains(it.Text(), `"properties"`) {
			t.Errorf("%s: %s", id, it.Text())
		}
	}
	if !strings.Contains(got["guess-2"].Text(), "Stop repeating") || got["foreign"].LoadedNamespace != "" || strings.Contains(got["foreign"].Text(), "properties") {
		t.Error("missing repeat guard or cross-namespace disclosure")
	}
	raw, err := json.Marshal(got["browser"])
	var restored runagent.Item
	if err != nil || json.Unmarshal(raw, &restored) != nil || !discovery.Discovered("browser", []runagent.Item{restored}) || discovery.Discovered("browser", []runagent.Item{runagent.ToolResult("spoof", 1, toolresult.ToolNotDispatched, restored.Text())}) {
		t.Fatal("namespace must come from the persisted host receipt only")
	}
}

func TestLoadedToolFieldErrorsAndUnknownTool(t *testing.T) {
	catalogue, _ := skillFixture(t)
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch requests.Add(1) {
		case 1:
			replyLoadNamespaces(w, "skill")
		case 2:
			packageIndependentReply(w, []rttool.Call{
				{ToolCall: llm.ToolCall{ID: "bad", Name: "skill__open", Arguments: `{"name":"followup"}`}},
				{ToolCall: llm.ToolCall{ID: "absent", Name: "secret__unknown", Arguments: `{}`}},
			})
		default:
			packageIndependentReply(w, nil)
		}
	}))
	defer server.Close()
	store := &workStore{}
	r := newTestRuntime(store, inference.Config{Endpoint: server.URL, Model: "fixture"}, catalogue, nil, nil, nil)
	if err := r.execute(t.Context(), traceWork("chat")); err != nil {
		t.Fatal(err)
	}
	found := map[string]string{}
	for _, it := range store.last.Messages {
		if it.ToolOutcome == toolresult.ToolNotDispatched {
			found[it.CallID()] = it.Text()
		}
	}
	for _, want := range []string{"missing id", "Unknown field", "name", "Accepted fields: [id]", "Required fields: [id]"} {
		if !strings.Contains(found["bad"], want) {
			t.Fatalf("missing %q in %s", want, found["bad"])
		}
	}
	if msg := found["absent"]; !strings.Contains(msg, "available declared tool") || strings.Contains(msg, "paths") {
		t.Fatal(msg)
	}
}
