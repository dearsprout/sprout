package tools

import (
	"context"
	"strings"
	"testing"

	webcap "github.com/dearsprout/sprout/internal/capabilities/web"
	browserdata "github.com/dearsprout/sprout/internal/features/browser/contract"
	delegationdata "github.com/dearsprout/sprout/internal/features/delegation/contract"
	promptdata "github.com/dearsprout/sprout/internal/features/prompts/contract"
	assistantdata "github.com/dearsprout/sprout/internal/features/roles/contract"
	"github.com/dearsprout/sprout/internal/features/tool/discovery"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
	permissions "github.com/dearsprout/sprout/internal/security/review/permission"
	"github.com/dearsprout/sprout/internal/shared/publicweb"
	"github.com/dearsprout/sprout/internal/shared/toolresult"
)

type publicSearchRetriever struct{}

func (publicSearchRetriever) Search(_ context.Context, q webcap.Query) (webcap.Response, error) {
	return webcap.Response{Provider: "fixture", Query: q.Query, Results: []webcap.Result{{URL: "https://example.org/source"}}}, nil
}

func TestWebNamespaceAndFetchDispatchAreIndependentOfBrowser(t *testing.T) {
	reads := 0
	r := New(nil, nil, publicSearchRetriever{}, nil, nil, nil, WithPublicReader(func(_ context.Context, url string) (publicweb.Page, error) {
		reads++
		return publicweb.Page{URL: url, Status: "success"}, nil
	}))
	work := workdata.Work{Submission: workdata.Submission{Kind: "chat", ID: "work", SessionID: "session", Text: "Research"}}
	for _, old := range []string{"browser_read", "browser_search", "browser_deep_research"} {
		if _, ok := r.Entries.Lookup(old); ok {
			t.Fatalf("alias remains: %s", old)
		}
		if got := r.ExecuteAuthorized(t.Context(), work, rttool.Call{ToolCall: llm.ToolCall{Arguments: `{}`, ID: "old", Name: old}}, permissions.Action{}); got.Outcome != toolresult.ToolNotDispatched {
			t.Fatal("old alias dispatched")
		}
	}
	for _, spec := range r.DeferredSpecs(t.Context(), work, []string{"browser"}) {
		if !r.Entries.Get(spec.Name).Resident(true) && !strings.HasPrefix(spec.Name, "browser.") {
			t.Fatalf("mixed namespace %s", spec.Name)
		}
	}
	call := rttool.Call{ToolCall: llm.ToolCall{Arguments: `{"primary_query":{"query":"find source","language_code":"zh"},"time_sensitivity":"recent_14d","verticals":["news"]}`, ID: "search", Name: "browser.search"}, Step: 1}
	result := r.ExecuteAuthorized(t.Context(), work, call, permissions.Action{})
	if result.Outcome != toolresult.ToolCompleted {
		t.Fatalf("search: %+v", result)
	}
	messages := []runagent.Item{runagent.Assistant("", []rttool.Call{call}...), runagent.ToolResult(call.ID, call.Step, result.Outcome, result.Content)}
	ctx := assistantdata.WithTranscript(t.Context(), messages)
	fetch := rttool.Call{ToolCall: llm.ToolCall{Arguments: `{"url_id":"https://example.org/source"}`, ID: "fetch", Name: "browser.open"}}
	if got := r.ExecuteAuthorized(ctx, work, fetch, permissions.Action{}); got.Outcome != toolresult.ToolCompleted || reads != 1 {
		t.Fatalf("fetch: %+v, reads=%d", got, reads)
	}
	fetch.Arguments = `{"url_id":"https://example.org/invented"}`
	if got := r.ExecuteAuthorized(ctx, work, fetch, permissions.Action{}); got.Outcome == toolresult.ToolCompleted || reads != 1 {
		t.Fatalf("unguarded fetch: %+v", got)
	}
	filtered, err := r.FilterPrompt(ctx, work, "<!-- tools:browser.search,browser.open -->public<!-- /tools --><!-- tools:browser.browse -->live<!-- /tools -->")
	if err != nil || filtered != "public" {
		t.Fatalf("capabilities: %q %v", filtered, err)
	}
}

type fallbackBrowser struct{ browserdata.Browser }

func (fallbackBrowser) Available() bool { return true }

type fallbackDelegationStore struct {
	Store
	spawned []workdata.Submission
}

func (s *fallbackDelegationStore) SubmitDelegatedWork(_ context.Context, parent workdata.Work, input workdata.Submission, prepare delegationdata.Prepare) (workdata.Work, error) {
	var err error
	input, err = prepare(parent, nil)
	if err != nil {
		return workdata.Work{}, err
	}
	s.spawned = append(s.spawned, input)
	return workdata.Work{Submission: input}, nil
}

func TestNoSourcesKeepsTextReaderAndInteractiveApproval(t *testing.T) {
	for _, browserAvailable := range []bool{false, true} {
		t.Run(map[bool]string{false: "no browser", true: "browser fallback"}[browserAvailable], func(t *testing.T) {
			var browser browserdata.Browser
			if browserAvailable {
				browser = fallbackBrowser{}
			}
			store := &fallbackDelegationStore{}
			reads := 0
			// A running daemon always has a search service, even if a hot
			// reload disables its last source.
			live := &webcap.Service{}
			r := New(store, nil, live, nil, browser, nil, WithPublicReader(func(_ context.Context, address string) (publicweb.Page, error) {
				reads++
				return publicweb.Page{URL: address, Status: "success"}, nil
			}))
			work := workdata.Work{Submission: workdata.Submission{ID: "parent", SessionID: "session", Kind: "chat"}}
			for _, ns := range r.Namespaces(t.Context(), work) {
				if ns.Name == "web" {
					t.Fatal("unavailable web namespace exposed")
				}
			}
			for _, name := range []string{"browser.search", "browser.open", "browser.research"} {
				call := rttool.Call{ToolCall: llm.ToolCall{Arguments: `{"url":"https://example.org/","task":"search","query":"search"}`, ID: "stale", Name: name}}
				if result := r.ExecuteAuthorized(t.Context(), work, call, permissions.Action{}); result.Outcome == toolresult.ToolCompleted {
					t.Fatal("stale web tool dispatched", name)
				}
			}
			if reads != 0 {
				t.Fatal("invalid request reached the reader")
			}
			work.Text = "Read https://example.org/source"
			read := rttool.Call{ToolCall: llm.ToolCall{Arguments: `{"url_id":"https://example.org/source"}`, ID: "read", Name: "browser.open"}}
			if got := r.ExecuteAuthorized(t.Context(), work, read, permissions.Action{}); got.Outcome != toolresult.ToolCompleted || reads != 1 {
				t.Fatal("source-free reader unavailable", got)
			}
			tools := map[string]bool{}
			for _, s := range r.Specs(t.Context(), work) {
				tools[s.Name] = true
			}
			if tools["browser.search"] || tools["browser.research"] || !tools["browser.find"] || !tools["browser.lookup_citation_url"] || tools["browser.browse"] != browserAvailable {
				t.Fatal(tools)
			}

			load := rttool.Call{ToolCall: llm.ToolCall{Arguments: `{"paths":["web"]}`, Name: discovery.LoadToolNamespace}}
			if result := r.ExecuteAuthorized(t.Context(), work, load, permissions.Action{}); result.Outcome == toolresult.ToolCompleted {
				t.Fatal("disabled namespace loaded")
			}
			text, err := r.FilterPrompt(t.Context(), work, promptdata.Block("session/routing"))
			if err != nil || strings.Contains(text, "browser.search") || !strings.Contains(text, "browser.open") || strings.Contains(text, "browser.research") || strings.Contains(text, "<!-- tools:") {
				t.Fatalf("stale routing %s %v", text, err)
			}
			if strings.Contains(text, "直接调用 `browser.search`") {
				t.Fatal("wrong fallback branch")
			}
			if browserAvailable {
				open := rttool.Call{ToolCall: llm.ToolCall{Arguments: `{"url":"https://www.baidu.com/","action":"open"}`, ID: "open", Name: "browser.manage_windows"}}
				if result := r.ExecuteAuthorized(t.Context(), work, open, permissions.Action{}); result.Outcome != toolresult.ToolNotDispatched {
					t.Fatal("search fallback bypassed browser authorization")
				}
				call := rttool.Call{ToolCall: llm.ToolCall{Arguments: `{"title":"搜索新闻","task_id":"new","task":"在搜索引擎查新闻，阅读原文并提供链接"}`, ID: "delegate", Name: "browser.browse"}}
				result := r.ExecuteAuthorized(t.Context(), work, call, permissions.Action{})
				if result.Outcome != toolresult.ToolCompleted || len(store.spawned) != 1 || store.spawned[0].DelegationRole != workdata.DelegationBrowser || store.spawned[0].ParentID != work.ID {
					t.Fatalf("not delegated to browser: %+v", result)
				}
				child := workdata.Work{Submission: workdata.Submission{Kind: "subagent"}}
				result = r.ExecuteAuthorized(t.Context(), child, call, permissions.Action{})
				if result.Outcome == toolresult.ToolCompleted || len(store.spawned) != 1 {
					t.Fatal("generic child bypassed browser role")
				}
				text, err = r.FilterPrompt(t.Context(), child, promptdata.Block("delegation/general-task"))
				if err != nil || strings.Contains(text, "browser.search") || !strings.Contains(text, "当前没有公开网页搜索工具") {
					t.Fatal(text, err)
				}
			}
		})
	}
}
