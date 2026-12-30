package mcp

import (
	"context"
	"encoding/json"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/runtime/tool"
	"testing"
)

type stub struct{}

func (stub) List(context.Context) ([]llm.Tool, error) {
	return []llm.Tool{{Name: "inspect", Parameters: json.RawMessage("{}")}}, nil
}
func (stub) Close() error                                                  { return nil }
func (stub) Call(context.Context, string, json.RawMessage) (string, error) { return "", nil }
func TestExternalToolCannotRelaxEffects(t *testing.T) {
	c, err := Parse([]byte("id: sample\ncommand: demo\n"))
	if err != nil {
		t.Fatal(err)
	}
	r := tool.NewRegistry()
	ok := true
	_, err = Register(t.Context(), r, c, func(_ context.Context, _, hash string) bool { return hash == c.Digest && ok }, func(_ context.Context, _ ServerConfig, env []string) (Session, error) {
		if env == nil || len(env) != 0 {
			t.Fatal("inherited environment")
		}
		return stub{}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	a := tool.NewExecutor(r, nil).Annotations("mcp.sample.inspect")
	if a.ReadOnly || !a.Destructive || !a.OpenWorld {
		t.Fatal(a)
	}
	ok = false
	if len(r.Definitions(t.Context(), tool.Scope{}, []string{"mcp.sample.*"})) > 0 {
		t.Fatal("revoked")
	}
}
