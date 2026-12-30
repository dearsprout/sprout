package model

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/dearsprout/sprout/internal/runtime/llm"
)

func TestPrivateProgressBothProtocols(t *testing.T) {
	for _, responses := range []bool{false, true} {
		url := "https://test.invalid"
		payload := strings.Repeat("汉", 32768)
		wire := []string{
			`{"choices":[{"delta":{"reasoning_content":"PRIVATE思"}}]}`,
			`{"choices":[{"delta":{"content":"字"}}]}`,
			`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"a","function":{"name":"page__","arguments":""}}]}}]}`,
			`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"name":"write","arguments":"` + payload + `"}}]},"finish_reason":"tool_calls"}]}`,
		}
		if responses {
			url += "/responses"
			wire = []string{
				`{"type":"response.reasoning_summary_text.delta","delta":"PRIVATE思"}`,
				`{"type":"response.output_text.delta","delta":"字"}`,
				`{"type":"response.output_item.added","output_index":1,"item":{"type":"function_call","name":"page__write"}}`,
				`{"type":"response.function_call_arguments.delta","output_index":1,"delta":"` + payload + `"}`,
				`{"type":"response.completed","response":{"status":"completed","output":[{"type":"function_call","name":"page__write","call_id":"a","arguments":"{}"}]}}`,
			}
		}
		transport := resultTransport(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(strings.NewReader("data: " + strings.Join(wire, "\n\ndata: ") + "\n\n"))}, nil
		})
		client := NewWithTransport(Config{Endpoint: url, Model: "fake"}, transport)
		var events []llm.StreamProgress
		ctx := llm.WithProgress(context.Background(), func(p llm.StreamProgress) { events = append(events, p) })
		_, err := client.Complete(ctx, llm.Request{Model: "fake", Tools: []llm.Tool{{Name: "page.write", Parameters: json.RawMessage("{}")}}}, nil)
		if err != nil {
			t.Fatal(err)
		}
		var thought, output int
		for _, e := range events {
			thought += e.ThinkingChars
			output += e.OutputChars
			if e.Arguments && e.OutputChars > 0 && e.Tool != "page.write" {
				t.Fatal(e)
			}
		}
		raw, _ := json.Marshal(events)
		if thought != 8 || output != 32769 || strings.Contains(string(raw), "PRIVATE") || strings.Contains(string(raw), "page__") {
			t.Fatal(string(raw))
		}
	}
}

func TestProgressNeverProjectsUntrustedName(t *testing.T) {
	ctx := llm.WithProgress(t.Context(), func(p llm.StreamProgress) {
		if p.Tool != "" {
			t.Fatal(p)
		}
	})
	r := meter(ctx, strings.NewReader(""), nil).(*progressReader)
	r.arguments("PRIVATE", "{}")
}
