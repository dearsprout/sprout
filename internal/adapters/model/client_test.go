package model

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dearsprout/sprout/internal/runtime/llm"
)

func TestChatStream(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer example" {
			t.Errorf("unexpected request %s", r.URL.Path)
		}
		var body struct {
			Model    string          `json:"model"`
			Stream   bool            `json:"stream"`
			Options  map[string]bool `json:"stream_options"`
			Messages []chatMessage   `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		if body.Model != "fake-alt" || !body.Stream || !body.Options["include_usage"] || len(body.Messages) != 2 || body.Messages[1].Content != "What changed?" {
			t.Errorf("unexpected model payload: %+v", body)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, `data: {"choices":[{"delta":{"reasoning_content":"private thought"}}]}`+"\n\n")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"Hello \"}}]}\n\ndata: {\"choices\":[{\"delta\":{\"content\":\"world\"},\"finish_reason\":\"stop\"}]}\n\n")
		fmt.Fprint(w, `data: {"choices":[],"usage":{"prompt_tokens":17,"completion_tokens":9,"prompt_tokens_details":{"cached_tokens":8},"completion_tokens_details":{"reasoning_tokens":2}}}`+"\n\ndata: [DONE]\n\n")
	}))
	defer server.Close()

	var deltas []string
	var completed int
	client := New(Config{Endpoint: server.URL + "/v1", APIKey: "example", Model: "fake", Models: []string{"fake-alt"}})
	reply, err := client.Complete(t.Context(), llm.Request{
		Model: "fake-alt", System: "personal assistant", Messages: []llm.Message{llm.Text("user", "What changed?")},
	}, func(event llm.StreamEvent) error {
		if event.Kind == llm.TextDelta {
			deltas = append(deltas, event.Text)
		}
		if event.Kind == llm.ItemCompleted {
			completed++
		}
		return nil
	})
	if err != nil || reply.Message.Text() != "Hello world" || reply.Message.Reasoning() != "private thought" || len(deltas) != 2 {
		t.Fatalf("got reply %+v, deltas %q and error %v", reply, deltas, err)
	}
	if completed != 1 || reply.Usage != (llm.Usage{InputTokens: 17, OutputTokens: 9, CachedInputTokens: 8, ReasoningTokens: 2}) {
		t.Fatalf("completed=%d usage=%+v", completed, reply.Usage)
	}
}

func TestChatInterruptedAfterFinish(t *testing.T) {
	const finished = `data: {"choices":[{"delta":{"content":"ok"},"finish_reason":"stop"}]}` + "\n\n"
	for _, cause := range []error{context.Canceled, context.DeadlineExceeded} {
		stream := io.MultiReader(strings.NewReader(finished), stoppedStream{cause})
		reply, err := readChatStream(stream, nil)
		if !errors.Is(err, cause) || reply.Usage != (llm.Usage{}) || reply.Message.Text() != "" {
			t.Fatalf("reply=%+v error=%v", reply, err)
		}
	}
}

func TestChatStreamAssemblesToolCall(t *testing.T) {
	stream := []string{
		`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_a","function":{"name":"cron.","arguments":"{\"body\":"}}]}}]}`,
		`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"name":"create","arguments":"\"remind me\"}"}}]},"finish_reason":"tool_calls"}]}`,
	}
	reply, err := readChatStream(strings.NewReader(strings.Join(stream, "\n\n")+"\n\n"), nil)
	if err != nil {
		t.Fatal(err)
	}
	want := llm.ToolCall{ID: "call_a", Name: "cron.create", Arguments: `{"body":"remind me"}`}
	if len(reply.Message.Calls()) != 1 || reply.Message.Calls()[0] != want {
		t.Fatalf("tool calls = %+v, want %+v", reply.Message.Calls(), want)
	}
}

func TestResponsesReplaysNativeItems(t *testing.T) {
	var requests int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if r.URL.Path != "/v1/responses" {
			t.Errorf("request path = %s", r.URL.Path)
		}
		var body struct {
			Store bool              `json:"store"`
			Input []json.RawMessage `json:"input"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Store {
			t.Errorf("unexpected responses request body: %+v, err=%v", body, err)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		if requests == 1 {
			fmt.Fprint(w, `data: {"type":"response.completed","response":{"status":"completed","output":[{"type":"reasoning","encrypted_content":"opaque"},{"type":"function_call","call_id":"c1","name":"connector__search","arguments":"{\"query\":\"planning\"}"}]}}`+"\n\n")
			return
		}
		if len(body.Input) != 4 || !strings.Contains(string(body.Input[1]), `"type":"reasoning"`) || !strings.Contains(string(body.Input[3]), `"call_id":"c1"`) {
			t.Errorf("opaque reasoning or tool result omitted: %s", body.Input)
		}
		fmt.Fprint(w, `data: {"type":"response.output_text.delta","delta":"Done"}`+"\n\n"+`data: {"type":"response.completed","response":{"status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"Done"}]}]}}`+"\n\n")
	}))
	defer server.Close()
	client := New(Config{Endpoint: server.URL + "/v1/responses", Model: "fake"})
	request := llm.Request{Messages: []llm.Message{llm.Text("user", "Plan this")}}
	first, err := client.Complete(t.Context(), request, nil)
	if err != nil || len(first.Message.Calls()) != 1 {
		t.Fatalf("got %+v and %v", first, err)
	}
	request.Messages = append(request.Messages, first.Message, llm.Result("c1", false, llm.Part{Type: "text", Text: "planning"}))
	var delta string
	last, err := client.Complete(t.Context(), request, func(event llm.StreamEvent) error {
		s := event.Text
		delta += s
		return nil
	})
	if err != nil || last.Message.Text() != "Done" || delta != "Done" {
		t.Fatalf("got %+v, delta=%q, err=%v", last, delta, err)
	}
}

func TestIncompleteStreamAndCallbackFailure(t *testing.T) {
	first := `data: {"choices":[{"delta":{"content":"partial"}}]}` + "\n\n"
	if _, err := readChatStream(strings.NewReader(first), nil); err == nil {
		t.Fatal("incomplete stream was treated as final")
	}
	want := errors.New("event sink unavailable")
	if _, err := readChatStream(strings.NewReader(first), func(llm.StreamEvent) error { return want }); !errors.Is(err, want) {
		t.Fatalf("callback error = %v, want %v", err, want)
	}
}

func TestProviderStreamFailureDiagnostics(t *testing.T) {
	const partialTool = `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"partial","function":{"name":"artifact.write","arguments":"{}"}}]}}]}` + "\n\n"
	tests := []struct {
		name string
		read func(string) (llm.Response, error)
		wire string
		want string
	}{
		{
			name: "chat with a partial tool",
			read: func(wire string) (llm.Response, error) { return readChatStream(strings.NewReader(wire), nil) },
			wire: partialTool + `data: {"error":{"type":"server_error","code":"rate_limit_exceeded","message":"private conversation","param":"private_file"}}` + "\n\n",
			want: "chat stream reported an upstream error; type=server_error; code=rate_limit_exceeded",
		},
		{
			name: "responses failure",
			read: func(wire string) (llm.Response, error) {
				return readResponsesStream(strings.NewReader(wire), nil)
			},
			wire: `data: {"type":"response.failed","response":{"error":{"code":"server_error","type":"private_identifier","message":"private prompt"}}}` + "\n\n",
			want: "responses stream reported an upstream error; code=server_error",
		},
		{
			name: "responses incomplete",
			read: func(wire string) (llm.Response, error) {
				return readResponsesStream(strings.NewReader(wire), nil)
			},
			wire: `data: {"type":"response.incomplete","response":{"incomplete_details":{"reason":"max_output_tokens"}}}` + "\n\n",
			want: "llm: truncated_tool_call",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			reply, err := test.read(test.wire)
			if err == nil || diagnostic(err) != test.want || len(reply.Message.Calls()) != 0 {
				t.Fatalf("got reply %+v and error %v, want no tool calls and %q", reply, err, test.want)
			}
		})
	}
}

func diagnostic(err error) string {
	var p *llm.ProviderError
	if errors.As(err, &p) {
		return p.Label
	}
	return err.Error()
}
