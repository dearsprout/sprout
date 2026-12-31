package model

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/dearsprout/sprout/internal/runtime/llm"
)

func TestThinkingWireContract(t *testing.T) {
	for _, mode := range []llm.ThinkingMode{llm.ThinkingDefault, llm.ThinkingEnabled, llm.ThinkingLow, llm.ThinkingDisabled} {
		t.Run(string(mode), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body map[string]any
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Fatal(err)
				}
				v, found := body["enable_thinking"]
				if found != (mode != llm.ThinkingDefault) || found && v != (mode != llm.ThinkingDisabled) {
					t.Errorf("thinking=%v", v)
				}
				if effort, ok := body["reasoning_effort"]; ok != (mode == llm.ThinkingLow) || ok && effort != "low" {
					t.Errorf("unexpected effort %v", effort)
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`))
			}))
			defer server.Close()
			_, err := New(Config{Endpoint: server.URL + "/v1", Model: "fixture"}).Complete(t.Context(), llm.Request{Thinking: mode}, nil)
			if err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestResponsesRegistrationRestrictsSharedThinkingSpec(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		if _, found := body["enable_thinking"]; found {
			t.Error("explicit thinking sent to responses")
		}
		_, _ = w.Write([]byte(`{"status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"ok"}]}]}`))
	}))
	defer server.Close()
	config := Config{Endpoint: server.URL + "/v1/responses/", Model: "vision", Specs: []llm.ModelSpec{{Name: "vision", Thinking: []llm.ThinkingMode{"default", "disabled"}}}}
	c, err := llm.NewClient(Registrations(map[string]Config{"p": config}))
	if err != nil {
		t.Fatal(err)
	}
	out, err := c.Complete(t.Context(), llm.Request{Model: "p/vision", Thinking: llm.ThinkingDisabled}, nil)
	if err != nil || out.Message.Text() != "ok" || len(config.Specs[0].Thinking) != 2 {
		t.Fatal(err, out)
	}
}
