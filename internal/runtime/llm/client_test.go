package llm_test

import (
	"bytes"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/runtime/llm/llmtest"
	"github.com/dearsprout/sprout/internal/shared/telemetry"
)

func TestRouteAndPrivateParts(t *testing.T) {
	p := &llmtest.Script{Replies: []llmtest.Reply{{Response: llm.Response{Message: llm.Message{Role: "assistant", Parts: []llm.Part{{Type: "text", Text: "ok"}}}}}}}
	c, err := llm.NewClient(map[string]llm.ProviderRegistration{"p": {Provider: p, Models: []llm.ModelSpec{{Name: "a/b"}}}})
	if err != nil {
		t.Fatal(err)
	}
	q := llm.Request{Model: "p/a/b", Messages: []llm.Message{{Role: "assistant", Parts: []llm.Part{{Type: "reasoning", Signature: "private", Provider: &llm.ProviderMeta{Provider: "p", Model: "a"}}, {Type: "text", Text: "x"}}}}}
	if _, err = c.Complete(t.Context(), q, nil); err != nil || len(p.Requests[0].Messages[0].Parts) != 1 || len(q.Messages[0].Parts) != 2 || p.Requests[0].Model != "a/b" {
		t.Fatal(err, p.Requests)
	}
	q.Thinking = "invalid"
	var capability *llm.CapabilityError
	if _, err = c.Complete(t.Context(), q, nil); !errors.As(err, &capability) || len(p.Requests) != 1 {
		t.Fatal(err)
	}
	q.Thinking = ""
	q.Messages = []llm.Message{{Role: "tool", Parts: []llm.Part{{Type: "tool_result", ToolResult: &llm.ToolResult{CallID: "missing"}}}}}
	if _, err = c.Complete(t.Context(), q, nil); err == nil || len(p.Requests) != 1 {
		t.Fatal(err)
	}
}

func TestThinkingAtSelectedRoute(t *testing.T) {
	ok := llmtest.Reply{Response: llm.Response{Message: llm.Assistant("ok")}}
	provider := &llmtest.Script{}
	spec := llm.ModelSpec{Name: "vision", Thinking: []llm.ThinkingMode{llm.ThinkingEnabled, llm.ThinkingDisabled}}
	client, err := llm.NewClient(map[string]llm.ProviderRegistration{
		"p":       {Provider: provider, Models: []llm.ModelSpec{spec, {Name: "fixed"}}},
		"limited": {Provider: provider, Models: []llm.ModelSpec{spec}, DefaultThinkingOnly: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		model           string
		requested, want llm.ThinkingMode
	}{
		{"p/vision", "enabled", "enabled"}, {"p/vision", "disabled", "disabled"},
		{"p/vision", "", "default"}, {"p/vision", "default", "default"},
		{"p/fixed", "enabled", "default"}, {"p/fixed", "disabled", "default"},
		{"limited/vision", "disabled", "default"}, {"limited/vision", "enabled", "default"},
	} {
		var log bytes.Buffer
		ctx := telemetry.WithLogger(t.Context(), slog.New(slog.NewJSONHandler(&log, nil)))
		provider.Replies = []llmtest.Reply{ok}
		q := llm.Request{Model: tc.model, Thinking: tc.requested, System: "PRIVATE"}
		response, err := client.Complete(ctx, q, nil)
		if err != nil || response.Message.Text() != "ok" || provider.Requests[len(provider.Requests)-1].Thinking != tc.want {
			t.Fatalf("%+v: %v %+v", tc, err, provider.Requests)
		}
		if tc.requested != "" && tc.want != tc.requested {
			if s := log.String(); !strings.Contains(s, `"thinking_requested":"`+string(tc.requested)+`"`) || !strings.Contains(s, `"thinking_effective":"default"`) || strings.Contains(s, "PRIVATE") {
				t.Fatal(s)
			}
		}
	}
}
