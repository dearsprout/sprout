package tools

import (
	"testing"

	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
	permissions "github.com/dearsprout/sprout/internal/security/review/permission"
	"github.com/dearsprout/sprout/internal/shared/toolresult"
)

func TestBrowserOperationsRequireDedicatedRoleAtEveryEntry(t *testing.T) {
	r := New(nil, nil, nil, nil, fallbackBrowser{}, nil)
	root := workdata.Work{Submission: workdata.Submission{ID: "parent", SessionID: "s", Kind: "chat"}}
	child := workdata.Work{Submission: workdata.Submission{ID: "browser", SessionID: "s", Kind: "subagent", DelegationRole: workdata.DelegationBrowser}}
	operations := map[string]bool{"browser.observe": true, "browser.act": true, "browser.manage_tabs": true}
	for _, spec := range r.Specs(t.Context(), root) {
		if operations[spec.Name] {
			t.Fatal("root schema leaks page operation", spec.Name)
		}
	}
	for _, spec := range r.DeferredSpecs(t.Context(), root, []string{"browser"}) {
		if operations[spec.Name] {
			t.Fatal("namespace bypass", spec.Name)
		}
	}
	for name := range operations {
		call := rttool.Call{ToolCall: llm.ToolCall{Arguments: `{"id":"window"}`, ID: "forged", Name: name}}
		if out := r.ExecuteAuthorized(t.Context(), root, call, permissions.Action{}); out.Outcome != toolresult.ToolNotDispatched {
			t.Fatal("root dispatch bypass", name)
		}
		if _, required, err := r.ApprovalFor(t.Context(), root, 1, call); required || err != nil {
			t.Fatal("root approval bypass", name)
		}
		e, _ := r.Entries.Lookup(name)
		if !r.Available(e, child) {
			t.Fatal("browser role lost operation", name)
		}
	}
	for _, name := range []string{"browser.manage_windows"} {
		e, _ := r.Entries.Lookup(name)
		if !r.Available(e, root) {
			t.Fatal("management removed", name)
		}
	}
}
