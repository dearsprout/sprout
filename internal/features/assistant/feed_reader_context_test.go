package assistant

import (
	"encoding/json"
	inference "github.com/dearsprout/sprout/internal/adapters/model"
	feeddata "github.com/dearsprout/sprout/internal/features/feed/contract"
	"github.com/dearsprout/sprout/internal/features/feed/editorial"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func readerContextRuntime(t *testing.T, reply func(string, string) string) *Runtime {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			Messages []struct {
				Role, Content string
				ToolCalls     []json.RawMessage `json:"tool_calls"`
			} `json:"messages"`
		}
		if err := decodeModelFixture(r.Body, &input); err != nil || len(input.Messages) < 2 {
			t.Errorf("invalid fixture request: %+v, %v", input, err)
			http.Error(w, "invalid", http.StatusBadRequest)
			return
		}
		body := input.Messages[1].Content
		answer := reply(input.Messages[0].Content, body)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{
			"finish_reason": "stop", "message": map[string]any{"role": "assistant", "content": answer},
		}}})
	}))
	t.Cleanup(server.Close)
	return newTestRuntime(&workStore{}, inference.Config{Endpoint: server.URL, Model: "fixture"}, nil, nil, nil, nil)
}

func TestFeedReaderContextSelectsOnlyExactEvidence(t *testing.T) {
	packet := &feeddata.ReaderContext{Items: []feeddata.ReaderContextItem{
		{ID: "message:one", Kind: "message", Text: "a current interest"},
		{ID: "memory:other", Kind: "memory", Text: "unrelated private information"},
	}}
	for _, ids := range [][]string{{"unknown"}, {"message:one", "message:one"}, {strings.Repeat("x", 513)}, {"1", "2", "3", "4", "5", "6", "7"}} {
		if _, valid := editorial.SelectedFeedReaderContext(packet, ids); valid {
			t.Fatalf("accepted invalid context selection: %v", ids)
		}
	}
	got, valid := editorial.SelectedFeedReaderContext(packet, []string{"message:one"})
	if !valid || len(got) != 1 || got[0] != packet.Items[0] {
		t.Fatalf("lost exact source record: %+v, %v", got, valid)
	}
	packet.Items = append(packet.Items, packet.Items[0])
	if _, valid := editorial.SelectedFeedReaderContext(packet, []string{"message:one"}); valid {
		t.Fatal("accepted ambiguous source identity")
	}
	if got, valid := editorial.SelectedFeedReaderContext(nil, nil); !valid || got != nil {
		t.Fatal("stories may select no reader context")
	}
}
