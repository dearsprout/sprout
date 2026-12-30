package llmtest

import (
	"encoding/json"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"strings"
	"testing"
)

func TestRecordingOnlyReplaysSanitizedOrderedParts(t *testing.T) {
	q := llm.Request{Model: "a", System: "private"}
	p := &Script{Replies: []Reply{{Response: llm.Response{RequestID: "private", Message: llm.Message{Role: "assistant", Parts: []llm.Part{
		{Type: "reasoning", Signature: "private"},
		{Type: "text", Text: "private", Provider: &llm.ProviderMeta{Provider: "private"}},
		{Type: "tool_call", ToolCall: &llm.ToolCall{ID: "one", Name: "lookup", Arguments: `{"q":"private"}`}},
	}}}}}}
	var frames []Frame
	rec := Record(p, func(s string) string { return strings.ReplaceAll(s, "private", "redacted") }, func(f Frame) error { frames = append(frames, f); return nil })
	actual, err := rec.Complete(t.Context(), q, nil)
	if err != nil || actual.Message.Parts[1].Text != "private" {
		t.Fatal(err)
	}
	data, err := json.Marshal(frames)
	if err != nil || strings.Contains(string(data), "private") {
		t.Fatal("unsanitized recording")
	}
	replay := Replay(frames)
	if _, err := replay.Complete(t.Context(), llm.Request{}, nil); err == nil {
		t.Fatal("accepted different request")
	}
	var got []llm.StreamEvent
	r, err := replay.Complete(t.Context(), q, func(e llm.StreamEvent) error { got = append(got, e); return nil })
	if err != nil || len(got) != 2 || got[0].Text != "redacted" || got[1].ItemID != "one" || got[1].Name != "lookup" || r.Message.Parts[1].ToolCall.Arguments != `{"q":"redacted"}` {
		t.Fatal(err, got)
	}
	if _, err := replay.Complete(t.Context(), q, nil); err == nil {
		t.Fatal("reused exhausted recording")
	}
}
