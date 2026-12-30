package tools

import (
	"context"
	"strings"
	"testing"

	browser "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
	delegationdata "github.com/dearsprout/sprout/internal/features/delegation/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/job"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
	permissions "github.com/dearsprout/sprout/internal/security/review/permission"
	"github.com/dearsprout/sprout/internal/shared/toolresult"
)

type activeBrowser struct {
	fallbackBrowser
	snapshot browser.Snapshot
}

func (b activeBrowser) Get(context.Context, string, string) (browser.Snapshot, error) {
	return b.snapshot, nil
}

func (b activeBrowser) Reassign(_ context.Context, _, _, _ string, assign func() error) error {
	return assign()
}

type browserInputStore struct {
	fallbackDelegationStore
	inputs                int
	window, request, text string
}

func (s *browserInputStore) SendBrowserInput(_ context.Context, _ workdata.Work, window, request, text string, _ delegationdata.InputPolicy) (workdata.Work, error) {
	s.inputs++
	s.window, s.request, s.text = window, request, text
	return workdata.Work{Submission: workdata.Submission{ID: "existing-child"}, Work: job.Work[workdata.Resume]{State: "running"}}, nil
}

func (s *browserInputStore) RecoverBrowserInput(_ context.Context, _ workdata.Work, request, window, text string, _ delegationdata.Ownership) (workdata.Work, bool, error) {
	if request != s.request || window != s.window || text != s.text {
		return workdata.Work{}, false, nil
	}
	return workdata.Work{Submission: workdata.Submission{ID: "existing-child"}, Work: job.Work[workdata.Resume]{State: "running"}}, true, nil
}

func TestBrowseActiveWindowQueuesInsteadOfSpawningAndRecovers(t *testing.T) {
	for _, controller := range []browser.Controller{browser.Assistant, browser.User} {
		t.Run(string(controller), func(t *testing.T) {
			store := &browserInputStore{}
			b := activeBrowser{snapshot: browser.Snapshot{Run: browser.Run{ID: "window", WorkID: "existing-child", Runtime: "cloud", WorkStatus: "running", Status: browser.Ready, Controller: controller}}}
			r := New(store, nil, nil, nil, b, nil)
			parent := workdata.Work{Submission: workdata.Submission{ID: "parent", SessionID: "session", Kind: "chat"}}
			call := rttool.Call{ToolCall: llm.ToolCall{Arguments: `{"title":"搜索新闻","task_id":"window","task":"only temperature","url":"https://example.org/"}`, ID: "followup", Name: delegationdata.BrowserBrowse}}
			result := r.ExecuteAuthorized(t.Context(), parent, call, permissions.Action{})
			if len(store.spawned) != 0 {
				t.Fatal("created duplicate work")
			}
			if controller == browser.User {
				if result.Outcome == toolresult.ToolCompleted || store.inputs != 0 {
					t.Fatal("stole user control")
				}
				return
			}
			if result.Outcome != toolresult.ToolCompleted || store.inputs != 1 || store.window != "window" || !strings.Contains(store.text, "https://example.org/") || strings.Contains(store.text, "搜索新闻") {
				t.Fatal(result, store)
			}
			_, found, err := r.RecoverInterruptedDelegation(t.Context(), parent, call)
			if err != nil || !found || store.inputs != 1 {
				t.Fatal(found, err)
			}
		})
	}
}

func TestBrowseStartingDestinationDoesNotRequireReadProvenance(t *testing.T) {
	store := &fallbackDelegationStore{}
	r := New(store, nil, nil, nil, fallbackBrowser{}, nil)
	work := workdata.Work{Submission: workdata.Submission{ID: "parent", SessionID: "session", Kind: "chat", Text: "用百度帮我搜索新闻"}}
	call := rttool.Call{ToolCall: llm.ToolCall{Arguments: `{"title":"搜索新闻","task_id":"new","task":"用百度搜索新闻","url":"https://www.baidu.com/"}`, ID: "browse", Name: delegationdata.BrowserBrowse}}
	result := r.ExecuteAuthorized(t.Context(), work, call, permissions.Action{})
	if result.Outcome != toolresult.ToolCompleted || len(store.spawned) != 1 {
		t.Fatalf("destination rejected: %+v", result)
	}
	for _, raw := range []string{`{"title":"搜索新闻","task_id":"new","task":"search","url":"file:///etc/passwd"}`, `{"title":"搜索新闻","task_id":"new","task":"search","url":"https://name:secret@example.org/"}`} {
		call.Arguments = raw
		if got := r.ExecuteAuthorized(t.Context(), work, call, permissions.Action{}); got.Outcome == toolresult.ToolCompleted {
			t.Fatal("invalid destination accepted")
		}
	}
	if len(store.spawned) != 1 {
		t.Fatal("invalid destination delegated")
	}
}
