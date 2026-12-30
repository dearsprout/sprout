package model

import (
	"encoding/json"
	"github.com/dearsprout/sprout/internal/runtime/llm"

	"strings"
	"testing"
)

func TestInheritedToolHistoryEncodesForBothProvidersWithoutHostMetadata(t *testing.T) {
	request := llm.Request{System: "rules", Messages: []llm.Message{
		llm.Assistant("", llm.ToolCall{ID: "call1", Name: "browser.search", Arguments: `{"query":"topic"}`}),
		llm.Result("call1", false, llm.Part{Type: "text", Text: "source receipt"}),
	}}
	for name, body := range map[string]map[string]any{"responses": responsesRequest(request, "test"), "chat": Config{}.chatRequest(request, "test")} {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		text := string(raw)
		if strings.Count(text, "call1") != 2 || !strings.Contains(text, "browser.search") || !strings.Contains(text, "source receipt") {
			t.Fatalf("%s unpaired history: %s", name, text)
		}
		if strings.Contains(text, "sourceURLs") || strings.Contains(text, "host-only.example") || strings.Contains(text, "toolRound") {
			t.Fatalf("%s host metadata leaked: %s", name, text)
		}
	}
}
