package model

import (
	"encoding/json"
	"errors"
	"fmt"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestProviderRouterKeepsSameModelCredentialsSeparate(t *testing.T) {
	calls := map[string]int{}
	provider := func(id string) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls[id]++
			if r.Header.Get("Authorization") != "Bearer "+id || r.URL.Path != "/v1/chat/completions" {
				t.Error("wrong provider credential or route")
			}
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":\"%s\"},\"finish_reason\":\"stop\"}]}\n\n", id)
		}))
	}
	a, b := provider("a"), provider("b")
	defer a.Close()
	defer b.Close()
	client, err := llm.NewClient(Registrations(map[string]Config{
		"a": {Endpoint: a.URL + "/v1/chat/completions", APIKey: "a", Models: []string{"shared"}},
		"b": {Endpoint: b.URL + "/v1/chat/completions", APIKey: "b", Models: []string{"shared"}},
	}))
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"b", "a", "a"} {
		got, err := client.Complete(t.Context(), llm.Request{Model: id + "/shared", Messages: []llm.Message{llm.Text("user", "hi")}}, nil)
		if err != nil || got.Message.Text() != id {
			t.Fatalf("route %q: %q %v", id, got.Message.Text(), err)
		}
	}
	if _, err := client.Complete(t.Context(), llm.Request{Model: "missing/shared"}, nil); err == nil {
		t.Fatal("missing provider fell back")
	}
	if calls["a"] != 2 || calls["b"] != 1 {
		t.Fatal(calls)
	}
}

func TestProviderContracts(t *testing.T) {
	for _, responses := range []bool{false, true} {
		t.Run(fmt.Sprint(responses), func(t *testing.T) {
			count := 0
			endpoint := "/chat/completions"
			if responses {
				endpoint = "/responses"
			}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				count++
				raw, _ := io.ReadAll(r.Body)
				if strings.Contains(string(raw), "cache_control") || strings.Contains(string(raw), "CacheBreakpoints") {
					t.Error("automatic cache received manual markers")
				}
				if count == 1 {
					if responses {
						io.WriteString(w, `{"output":[{"type":"reasoning","id":"r","encrypted_content":"signature"},{"type":"function_call","call_id":"one","name":"m__read","arguments":"{}"}]}`)
					} else {
						io.WriteString(w, `{"choices":[{"finish_reason":"tool_calls","message":{"reasoning_content":"signature","tool_calls":[{"id":"one","function":{"name":"m__read","arguments":"{}"}}]}}]}`)
					}
					return
				}
				if strings.Contains(string(raw), "signature") != (count == 2) || !strings.Contains(string(raw), "one") {
					t.Error("private metadata or pairing mismatch")
				}
				if responses {
					io.WriteString(w, `{"status":"incomplete","incomplete_details":{"reason":"max_output_tokens"},"output":[{"type":"message","content":[{"type":"output_text","text":"partial"}]}],"usage":{"input_tokens":9}}`)
				} else {
					io.WriteString(w, `{"choices":[{"finish_reason":"length","message":{"content":"partial"}}],"usage":{"prompt_tokens":9}}`)
				}
			}))
			defer srv.Close()
			client, err := llm.NewClient(Registrations(map[string]Config{"p": {Endpoint: srv.URL + "/v1" + endpoint, Models: []string{"a", "b"}}}))
			if err != nil {
				t.Fatal(err)
			}
			req := llm.Request{Model: "p/a", Messages: []llm.Message{{Role: "user", Parts: []llm.Part{{Type: "text", Text: "read"}}}}, Tools: []llm.Tool{{Name: "m.read", Parameters: json.RawMessage(`{"type":"object"}`)}}, CacheBreakpoints: []int{0}}
			res, err := client.Complete(t.Context(), req, nil)
			if err != nil {
				t.Fatal(err)
			}
			if res.StopReason != "tool_use" || res.Message.Parts[1].ToolCall.ID != "one" || res.Message.Parts[1].ToolCall.Name != "m.read" {
				t.Fatal(res)
			}
			req.Messages = append(req.Messages, res.Message, llm.Message{Role: "tool", Parts: []llm.Part{{Type: "tool_result", ToolResult: &llm.ToolResult{CallID: "one", Content: []llm.Part{{Type: "text", Text: "ok"}}}}}})
			for _, ref := range []string{"p/a", "p/b"} {
				req.Model = ref
				res, err = client.Complete(t.Context(), req, nil)
				if err != nil || res.StopReason != "max_tokens" || res.Usage.InputTokens != 9 {
					t.Fatal(err, res)
				}
			}
		})
	}
}

func TestRetryAfterAndOrderedParts(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	if retryAfter(now.Add(5*time.Second).Format(http.TimeFormat), now) != 5*time.Second {
		t.Fatal("HTTP date")
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "17")
		w.Header().Set("X-Request-ID", "limit-1")
		w.WriteHeader(429)
	}))
	defer srv.Close()
	client, err := llm.NewClient(Registrations(map[string]Config{"p": {Endpoint: srv.URL, Model: "test"}}))
	if err != nil {
		t.Fatal(err)
	}
	_, err = client.Complete(t.Context(), llm.Request{Model: "p/test"}, nil)
	var httpErr *llm.HTTPError
	if !errors.As(err, &httpErr) || httpErr.RetryAfter != 17*time.Second || httpErr.RequestID != "limit-1" {
		t.Fatal(err)
	}
	chat, err := readChatStream(strings.NewReader("data: "+`{"choices":[{"delta":{"reasoning_content":"a"}}]}`+"\n\ndata: "+`{"choices":[{"delta":{"content":"b"}}]}`+"\n\ndata: "+`{"choices":[{"delta":{"reasoning_content":"c"}}]}`+"\n\ndata: "+`{"choices":[{"delta":{"content":"d"},"finish_reason":"stop"}]}`+"\n\n"), nil)
	if err != nil || len(chat.Message.Parts) != 4 || chat.Message.Parts[2].Text != "c" {
		t.Fatal(chat, err)
	}
	res, err := decodeResponses(strings.NewReader(`{"output":[{"type":"message","content":[{"type":"output_text","text":"before"}]},{"type":"reasoning","id":"r","encrypted_content":"sig"},{"type":"function_call","call_id":"1","name":"file__read","arguments":"{}"},{"type":"reasoning","id":"s","encrypted_content":"sig2"}]}`))
	if err != nil || len(res.Message.Parts) != 4 || res.Message.Parts[1].Signature != "sig" || res.Message.Parts[3].Signature != "sig2" || res.Message.Parts[2].ToolCall.ID != "1" {
		t.Fatal(res, err)
	}
}

func TestExplicitPrefixMarkersAreOnTheLastContentBlock(t *testing.T) {
	request := llm.Request{System: "instructions", Messages: []llm.Message{
		{Role: "user", Parts: []llm.Part{{Type: "text", Text: "one"}, {Type: "text", Text: "two"}}},
		llm.Assistant("read", llm.ToolCall{ID: "r", Name: "file.read", Arguments: "{}"}),
		llm.Result("r", false, llm.Part{Type: "text", Text: "receipt"}),
		llm.Text("user", "next"),
	}, CacheBreakpoints: []int{0, 2}}
	raw, err := json.Marshal(Config{CacheControl: true}.chatRequest(request, "test"))
	if err != nil {
		t.Fatal(err)
	}
	var body struct {
		Messages []struct {
			Role    string
			Content json.RawMessage
			CallID  string `json:"tool_call_id"`
		}
	}
	if err = json.Unmarshal(raw, &body); err != nil || len(body.Messages) != 5 {
		t.Fatal(string(raw), err)
	}
	for i, m := range body.Messages {
		count := strings.Count(string(m.Content), `"cache_control":{"type":"ephemeral"}`)
		if i != 1 && i != 3 {
			if count != 0 {
				t.Fatal(string(raw))
			}
			continue
		}
		var blocks []struct {
			Text  string
			Cache map[string]string `json:"cache_control"`
		}
		if count != 1 || json.Unmarshal(m.Content, &blocks) != nil || len(blocks) == 0 {
			t.Fatal(string(raw))
		}
		last := blocks[len(blocks)-1]
		if last.Cache["type"] != "ephemeral" || i == 1 && last.Text != "two" || i == 3 && (m.CallID != "r" || last.Text != "receipt") {
			t.Fatal(string(raw))
		}
	}
}
