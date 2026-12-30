package tools

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	browser "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
	permissions "github.com/dearsprout/sprout/internal/security/review/permission"
	"github.com/dearsprout/sprout/internal/shared/publicweb"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	"github.com/dearsprout/sprout/internal/shared/toolresult"
)

// Freeze the model-facing schema independently of the tool adapter.
func TestDelegationPublishedContract(t *testing.T) {
	r := New(&fallbackDelegationStore{}, nil, nil, nil, nil, nil)
	expected := map[string]string{
		"subagent.spawn": `{"type":"object","properties":{"title":{"type":"string","description":"一句话任务标题，最多 60 个字符。","minLength":1,"maxLength":60},"task":{"type":"string"}},"required":["title","task"],"additionalProperties":false}`,
		"subagent.list":  `{"type":"object","properties":{"id":{"type":"string","description":"子任务编号。填写时查看该任务的当前进度、步骤时间线、说明和结果。"}},"required":[],"additionalProperties":false}`,
		"subagent.send":  `{"type":"object","properties":{"id":{"type":"string"},"message":{"type":"string"}},"required":["id","message"],"additionalProperties":false}`,
		"subagent.close": `{"type":"object","properties":{"id":{"type":"string"}},"required":["id"],"additionalProperties":false}`,
	}
	for name, raw := range expected {
		entry, ok := r.LookupEntry(name)
		if !ok {
			t.Fatalf("missing %s", name)
		}
		wire, err := json.Marshal(entry.Spec.Parameters)
		if err != nil {
			t.Fatal(err)
		}
		var got, want any
		if err = json.Unmarshal(wire, &got); err != nil {
			t.Fatal(err)
		}
		if err = json.Unmarshal([]byte(raw), &want); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s schema changed: %s", name, wire)
		}
	}
	work := workdata.Work{Submission: workdata.Submission{ID: "parent", SessionID: "one", Kind: "chat"}}
	for _, args := range []string{`{}`, `{"title":"核对","task":null}`, `{"title":"核对","task":""}`, `{"title":"核对","task":"research","model":"override"}`} {
		got := r.ExecuteAuthorized(t.Context(), work, rttool.Call{ToolCall: llm.ToolCall{Arguments: args, ID: "call", Name: "subagent.spawn"}}, permissions.Action{})
		if got.Outcome != toolresult.ToolNotDispatched {
			t.Fatalf("invalid parameters dispatched: %s: %+v", args, got)
		}
	}
}

type taskRecoveryStore struct{ fallbackDelegationStore }

func (s *taskRecoveryStore) WorkByID(_ context.Context, session, id string) (workdata.Work, error) {
	for _, task := range s.spawned {
		if task.SessionID == session && task.ID == id {
			return workdata.Work{Submission: task}, nil
		}
	}
	return workdata.Work{}, recorderr.ErrNotFound
}

func TestDelegationTitleValidationAndRecovery(t *testing.T) {
	parent := workdata.Work{Submission: workdata.Submission{ID: "parent", SessionID: "room", Kind: "chat"}}
	for _, tc := range []struct {
		name, task string
		args       map[string]string
	}{
		{"subagent.spawn", "核对资料", map[string]string{"task": "核对资料"}},
		{"browser.research", "核对资料\n\n" + `{"slug":"reports"}`, map[string]string{"mission": "核对资料", "slug": "reports"}},
		{"browser.browse", "核对资料", map[string]string{"task_id": "new", "task": "核对资料", "url": "https://example.org/"}},
		{"browser.browse", "接着核对", map[string]string{"task_id": "window", "task": "接着核对"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := &taskRecoveryStore{}
			window := activeBrowser{snapshot: browser.Snapshot{Run: browser.Run{ID: "window", Runtime: "cloud", Controller: browser.Assistant, Status: browser.Ready, WorkID: "old", WorkStatus: "completed"}}}
			r := New(store, nil, publicSearchRetriever{}, nil, window, nil, WithPublicReader(func(context.Context, string) (publicweb.Page, error) {
				t.Fatal("dispatched reader")
				return publicweb.Page{}, nil
			}))
			call := rttool.Call{ToolCall: llm.ToolCall{ID: "delegate", Name: tc.name}, Step: 1}
			limit := strings.Repeat("资", 59) + "🌱"
			for _, title := range []string{"", " \t ", "两行\n标题", limit + "多"} {
				if title != "" {
					tc.args["title"] = title
				}
				raw, _ := json.Marshal(tc.args)
				call.Arguments = string(raw)
				got := r.ExecuteAuthorized(t.Context(), parent, call, permissions.Action{})
				if got.Outcome != toolresult.ToolNotDispatched || !strings.Contains(got.Content, "title") || len(store.spawned) != 0 {
					t.Fatal(title, got)
				}
			}
			tc.args["title"] = limit
			raw, _ := json.Marshal(tc.args)
			call.Arguments = string(raw)
			got := r.ExecuteAuthorized(t.Context(), parent, call, permissions.Action{})
			if got.Outcome != toolresult.ToolCompleted || len(store.spawned) != 1 || store.spawned[0].DelegationTitle != limit || store.spawned[0].Text != tc.task {
				t.Fatal(got, store.spawned)
			}
			if receipt, ok, err := r.RecoverInterruptedDelegation(t.Context(), parent, call); err != nil || !ok || !strings.Contains(receipt, store.spawned[0].ID) {
				t.Fatal(receipt, ok, err)
			}
			for key := range tc.args {
				if key != "title" && key != "slug" && key != "url" {
					continue
				}
				changed := call
				changed.Arguments = strings.Replace(call.Arguments, tc.args[key], "different", 1)
				if _, ok, err := r.RecoverInterruptedDelegation(t.Context(), parent, changed); err != nil || ok {
					t.Fatal("recovered different", key, err)
				}
			}
			if len(store.spawned) != 1 {
				t.Fatal("recovery resubmitted a task")
			}
		})
	}
}
