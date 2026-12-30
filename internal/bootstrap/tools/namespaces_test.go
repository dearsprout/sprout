package tools

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/dearsprout/sprout/internal/capabilities/skill"
	roledata "github.com/dearsprout/sprout/internal/features/roles/contract"
	"github.com/dearsprout/sprout/internal/features/tool/discovery"
	"github.com/dearsprout/sprout/internal/features/tool/dispatch"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
)

func (r *Registry) initialOnly(specs []llm.Tool) bool {
	for _, spec := range specs {
		if !r.Entries.Get(spec.Name).Resident(true) {
			return false
		}
	}
	return true
}

func TestNamespaceDiscoveryDoesNotGrantUnavailableTools(t *testing.T) {
	r := New(nil, nil, nil, nil, nil, nil)
	work := workdata.Work{Submission: workdata.Submission{Kind: "chat"}}
	initial := r.DeferredSpecs(t.Context(), work, nil)
	if len(initial) != 5 || !r.initialOnly(initial) {
		t.Fatalf("initial schemas: %+v", initial)
	}
	result := r.Execute(t.Context(), work, rttool.Call{ToolCall: llm.ToolCall{Arguments: `{"paths":["cron"]}`, Name: discovery.LoadToolNamespace}})
	loaded := discovery.LoadedToolNamespaces(result)
	if len(loaded) != 1 || loaded[0] != "cron" {
		t.Fatal(result)
	}
	for _, spec := range r.DeferredSpecs(t.Context(), work, []string{"cron"}) {
		if !r.Entries.Get(spec.Name).Resident(true) && !strings.HasPrefix(spec.Name, "cron.") {
			t.Fatalf("leaked schema: %s", spec.Name)
		}
	}
	for _, name := range []string{"wallet", "missing", "browser"} {
		result := r.Execute(t.Context(), work, rttool.Call{ToolCall: llm.ToolCall{Arguments: `{"namespace":"` + name + `"}`, Name: discovery.LoadToolNamespace}})
		if !strings.Contains(result, `"error"`) {
			t.Fatalf("unavailable %s: %s", name, result)
		}
	}
	// Cached discovery is never carried over to a specialist's tool authority.
	work.Kind = "subagent"
	work.DelegationRole = workdata.DelegationPublicResearch
	if specs := r.DeferredSpecs(t.Context(), work, []string{"cron"}); len(specs) != 0 {
		t.Fatalf("cross-role schemas: %+v", specs)
	}
	result = r.Execute(t.Context(), work, rttool.Call{ToolCall: llm.ToolCall{Arguments: `{"paths":["cron"]}`, Name: discovery.LoadToolNamespace}})
	if !strings.Contains(result, `"error"`) {
		t.Fatal(result)
	}
}

func TestNamespaceLoadingHasNoEffectOrApprovalAndRechecksScope(t *testing.T) {
	r := New(nil, nil, nil, nil, nil, nil)
	work := workdata.Work{Submission: workdata.Submission{Kind: "chat"}}
	if r.HasEffect(rttool.Call{ToolCall: llm.ToolCall{Name: discovery.LoadToolNamespace}}) {
		t.Fatal("loading classified as effect")
	}
	_, approval, err := r.ApprovalFor(t.Context(), work, 1, rttool.Call{ToolCall: llm.ToolCall{Arguments: `{"paths":["artifact"]}`, Name: discovery.LoadToolNamespace}})
	if err != nil || approval {
		t.Fatal(approval, err)
	}
	work.Kind = "subagent"
	work.DelegationDepth = 2
	if !slices.ContainsFunc(r.DeferredSpecs(t.Context(), work, []string{"artifact"}), func(t llm.Tool) bool { return t.Name == "artifact.write" }) {
		t.Fatal("delegate lost the ability to update existing text")
	}
	work.OnboardingPhase = "welcome"
	if len(r.Namespaces(t.Context(), work)) != 0 || len(r.DeferredSpecs(t.Context(), work, []string{"artifact"})) != 0 {
		t.Fatal("onboarding acquired tools")
	}
}

func TestDiscoveryCatalogKeepsBuiltinDeclarations(t *testing.T) {
	r := New(nil, nil, nil, nil, nil, nil)
	w := workdata.Work{Submission: workdata.Submission{Kind: "chat"}}
	role := &roledata.Role{Work: w, Registry: r, Skills: &skill.Catalog{}, Agent: agent.Agent{Tools: []string{"*"}}}
	ctx := t.Context()
	if err := dispatch.DeclareTools(ctx, role, true); err != nil {
		t.Fatal(err)
	}
	reg := role.Agent.Registry
	defs := func(ctx context.Context) []llm.Tool { return reg.Definitions(ctx, rttool.Scope{}, role.Agent.Tools) }
	names := func(tools []llm.Tool) []string {
		var out []string
		for _, d := range tools {
			out = append(out, d.Name)
		}
		return out
	}
	initial := names(defs(ctx))
	load := rttool.Call{ToolCall: llm.ToolCall{ID: "one", Name: discovery.LoadToolNamespace, Arguments: `{"paths":["cron"]}`}}
	raw := r.Execute(ctx, w, load)
	if strings.Contains(raw, "tool.call") || !slices.Equal(discovery.LoadedToolNamespaces(raw), []string{"cron"}) {
		t.Fatal("changed builtin result")
	}
	it := agent.ResultItem(load, rttool.Result{Text: raw, Trusted: true})
	ctx = agent.WithSnapshot(ctx, agent.Snapshot{Items: []agent.Item{it}})
	base, deferred := reg.BaseDefinitions(ctx, rttool.Scope{}, role.Agent.Tools)
	if !deferred || !slices.Equal(initial, names(base)) || slices.Contains(initial, "cron.create") || !slices.Contains(names(defs(ctx)), "cron.create") {
		t.Fatal("missing builtin tools or unstable base")
	}
	if _, deferred := reg.BaseDefinitions(ctx, rttool.Scope{}, initial); deferred {
		t.Fatal("unavailable groups exposed")
	}
}
