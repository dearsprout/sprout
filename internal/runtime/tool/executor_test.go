package tool

import (
	"context"
	"github.com/dearsprout/sprout/internal/runtime/hook"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"testing"
)

func TestDeclaredScopeDoesNotGrantExecution(t *testing.T) {
	reg := NewRegistry()
	ran := false
	d := Definition{Tool: llm.Tool{Name: "file.read", Parameters: []byte("{}")}, Version: "1", Annotations: Annotations{ReadOnly: true}, Handler: func(context.Context, Action) (Result, error) { ran = true; return Result{}, nil }}
	if err := reg.Register(d); err != nil {
		t.Fatal(err)
	}
	d.Parameters[0] = 'x'
	names := []string{"*"}
	got := reg.Definitions(t.Context(), Scope{}, names)
	if len(got) != 1 || string(got[0].Parameters) != "{}" {
		t.Fatal(got)
	}
	got[0].Parameters[1] = 'x'
	if string(reg.Definitions(t.Context(), Scope{}, names)[0].Parameters) != "{}" {
		t.Fatal("schema changed")
	}
	ex := NewExecutor(reg, nil)
	c := Call{ToolCall: llm.ToolCall{ID: "one", Name: "file.read", Arguments: "{}"}, Version: "1"}
	chain := Chain{Allowed: names}
	if v, err := ex.Execute(t.Context(), c, chain); err != nil || !v.IsError || ran {
		t.Fatal("missing approval did not fail closed")
	}
	chain.Hooks = []hook.Hook{{Event: hook.PreToolUse, Handler: func(context.Context, hook.Payload) (hook.Decision, error) {
		return hook.Decision{Rewrite: []byte(`{"value":1}`)}, nil
	}}}
	chain.Authorize = []Authorizer{func(_ context.Context, a Action) (hook.Decision, error) {
		if a.Arguments != `{"value":1}` || a.OriginalArguments != "{}" {
			t.Fatal("wrong action")
		}
		return hook.Decision{Verdict: hook.Allow}, nil
	}}
	if v, err := ex.Execute(t.Context(), c, chain); err != nil || v.IsError || !ran {
		t.Fatal(err, v)
	}
}

func TestUnauthorizedToolDoesNotExposeDiscoveryOrFields(t *testing.T) {
	reg := NewRegistry()
	d := Definition{Tool: Specification("private.write", []Field{Required("hidden")}), Version: "v1",
		Handler: func(context.Context, Action) (Result, error) { panic("unauthorized dispatch") }}
	reg.ResolveUndeclared = func(context.Context, Call) (string, string) { return "private.write", "private" }
	if err := reg.Register(d); err != nil {
		t.Fatal(err)
	}
	e := NewExecutor(reg, nil)
	var msg string
	for _, name := range []string{"private.write", "absent"} {
		for _, inferred := range []bool{false, true} {
			v, err := e.Execute(t.Context(), Call{ToolCall: llm.ToolCall{Name: name, NameInferred: inferred}}, Chain{Allowed: []string{"other"}})
			if err != nil || !v.IsError || v.Text == "" || msg != "" && v.Text != msg {
				t.Fatalf("%+v %v", v, err)
			}
			msg = v.Text
		}
	}
}

func TestWriteBatchRequiresOptInAndReceipts(t *testing.T) {
	reg := NewRegistry()
	for _, name := range []string{"file.write", "independent", "external", "file.read"} {
		d := Definition{Tool: Specification(name, nil), Version: "1", External: name == "external", Annotations: Annotations{ReadOnly: name == "file.read", Destructive: name != "file.read"}, Handler: func(context.Context, Action) (Result, error) { panic("unsafe dispatch") }}
		if name == "independent" || name == "external" {
			d.BatchSize = func(calls []llm.ToolCall) int { return len(calls) }
		}
		if err := reg.Register(d); err != nil {
			t.Fatal(err)
		}
	}
	// Only BatchSize may inspect this stub. Rejected groups must not reach Lookup.
	withStore := NewExecutor(reg, struct{ ReceiptStore }{})
	withoutStore := NewExecutor(reg, nil)
	first, second := llm.ToolCall{ID: "1", Name: "independent"}, llm.ToolCall{ID: "2", Name: "independent"}
	if withStore.BatchSize([]llm.ToolCall{first, second}) != 2 || withoutStore.BatchSize([]llm.ToolCall{first, second}) != 1 {
		t.Fatal("missing receipt requirement")
	}
	for _, tc := range [][2]llm.ToolCall{
		{first, first}, {first, {ID: "2", Name: "file.read"}}, {{ID: "1", Name: "file.read"}, second},
		{{ID: "1", Name: "file.write"}, {ID: "2", Name: "file.write"}}, {{ID: "1", Name: "external"}, {ID: "2", Name: "external"}},
	} {
		if withStore.BatchSize(tc[:]) != 1 {
			t.Fatal("unsafe prefix", tc)
		}
		if _, err := withStore.Batch(t.Context(), []Call{{ToolCall: tc[0]}, {ToolCall: tc[1]}}, Chain{}); err == nil {
			t.Fatal("unsafe batch accepted", tc)
		}
	}
}
