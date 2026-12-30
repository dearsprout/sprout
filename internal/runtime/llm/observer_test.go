package llm_test

import (
	"errors"
	"fmt"
	"testing"

	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/runtime/llm/llmtest"
)

func TestObserverAfterInstallAndOnProtocolErrors(t *testing.T) {
	usage := llm.Usage{InputTokens: 10, CachedInputTokens: 3, OutputTokens: 5, ReasoningTokens: 2}
	good := llmtest.Reply{Response: llm.Response{Usage: usage, Message: llm.Message{Role: "assistant", Parts: []llm.Part{{Type: "text", Text: "ok"}}}}}
	client := func(replies ...llmtest.Reply) *llm.Client {
		c, err := llm.NewClient(map[string]llm.ProviderRegistration{"p": {Provider: &llmtest.Script{Replies: replies}, Models: []llm.ModelSpec{{Name: "org/model"}}}})
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	c := client(good)
	var calls []llm.Call
	observe := llm.Observer(func(call llm.Call) { calls = append(calls, call) })
	c.SetObserver(observe)
	pinned := c.Pin(llm.WithCategory(t.Context(), "primary"))
	c.Install(client(llmtest.Reply{Err: fmt.Errorf("wrapped: %w", &llm.ProtocolError{Usage: usage})}, llmtest.Reply{Response: llm.Response{Usage: usage}}, llmtest.Reply{Err: errors.New("offline")}))
	req := llm.Request{Model: "p/org/model"}
	if _, err := c.Complete(pinned, req, nil); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if res, err := c.Complete(t.Context(), req, nil); err == nil || res.Usage != usage {
			t.Fatal("expected protocol error")
		}
	}
	if _, err := c.Complete(llm.WithCategory(t.Context(), "secondary"), req, nil); err == nil {
		t.Fatal("missing failure")
	}
	if len(calls) != 4 || calls[0].Category != "primary" || calls[1].Category != "unclassified" || calls[3].Usage != (llm.Usage{}) || calls[3].Category != "secondary" {
		t.Fatal(calls)
	}
	if calls[3].Provider != "p" || calls[3].Model != "org/model" || !calls[3].Failed {
		t.Fatal(calls)
	}
	for i, call := range calls[:3] {
		if call.Failed != (i != 0) || call.Model != "org/model" || call.Provider != "p" || call.Duration < 0 || call.Usage != usage {
			t.Fatal(i, call)
		}
	}
}
