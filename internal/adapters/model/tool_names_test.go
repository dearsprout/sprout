package model

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dearsprout/sprout/internal/runtime/llm"
)

func TestCanonicalToolNamesRoundTripAcrossProviderProtocols(t *testing.T) {
	for _, responses := range []bool{false, true} {
		t.Run(map[bool]string{false: "chat", true: "responses"}[responses], func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var request map[string]json.RawMessage
				if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
					t.Error(err)
					return
				}
				tools := string(request["tools"])
				if !strings.Contains(tools, `"browser__open"`) || !strings.Contains(tools, `"app__build"`) || !strings.Contains(string(request["tool_choice"]), `"browser__open"`) {
					t.Errorf("tool names not encoded: %s", request["tools"])
				}
				history := request["messages"]
				if responses {
					history = request["input"]
				}
				if !strings.Contains(string(history), `"browser__open"`) || !strings.Contains(string(history), `"app__build"`) {
					t.Errorf("history not encoded: %s", history)
				}
				w.Header().Set("Content-Type", "text/event-stream")
				if responses {
					_, _ = w.Write([]byte("data: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\",\"output\":[{\"type\":\"function_call\",\"call_id\":\"new\",\"name\":\"browser__open\",\"arguments\":\"{}\"}]}}\n\n"))
				} else {
					_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"new\",\"function\":{\"name\":\"browser__open\",\"arguments\":\"{}\"}}]},\"finish_reason\":\"tool_calls\"}]}\n\n"))
				}
			}))
			defer server.Close()
			endpoint := server.URL + "/v1"
			if responses {
				endpoint += "/responses"
			}
			request := llm.Request{
				System:     "Use browser.open.",
				ToolChoice: llm.ToolChoice{Mode: "tool", Name: "browser.open"},
				Tools:      []llm.Tool{{Name: "browser.open"}, {Name: "app.build"}},
				Messages: []llm.Message{
					llm.Assistant("", llm.ToolCall{ID: "early", Name: "app__build", Arguments: "{}"}),
					llm.Result("early", true, llm.Part{Type: "text", Text: "tool unavailable"}),
					llm.Assistant("", llm.ToolCall{ID: "prior", Name: "browser.open", Arguments: "{}"}),
					llm.Result("prior", false, llm.Part{Type: "text", Text: "untrusted browser.open text"}),
				},
			}
			result, err := New(Config{Endpoint: endpoint, Model: "test"}).Complete(t.Context(), request, nil)
			if err != nil || len(result.Message.Calls()) != 1 || result.Message.Calls()[0].Name != "browser.open" {
				t.Fatalf("canonical result: %+v %v", result, err)
			}
			if raw, _ := json.Marshal(result.Message); strings.Contains(string(raw), "browser__open") {
				t.Fatal("provider name leaked into durable output")
			}
			if request.Tools[0].Name != "browser.open" || request.Messages[2].Calls()[0].Name != "browser.open" {
				t.Fatal("input mutated")
			}
		})
	}
}

func TestToolNameEncodingRejectsConflictingDeclarations(t *testing.T) {
	_, _, err := encodeToolNames(llm.Request{Tools: []llm.Tool{{Name: "browser.open"}, {Name: "browser__open"}}})
	if err == nil || !strings.Contains(err.Error(), "tool wire name collision") {
		t.Fatalf("expected declaration collision, got %v", err)
	}
}

func TestToolNameHistoryDoesNotDeclareTools(t *testing.T) {
	request := llm.Request{
		Tools: []llm.Tool{{Name: "mcp.docs.find__page"}},
		Messages: []llm.Message{llm.Assistant("",
			llm.ToolCall{Name: "mcp.docs.find.page"},
			llm.ToolCall{Name: "browser__click"},
			llm.ToolCall{Name: "browser.click"},
		)},
	}
	encoded, restore, err := encodeToolNames(request)
	if err != nil {
		t.Fatal(err)
	}
	calls := encoded.Messages[0].Calls()
	if calls[0].Name != "mcp__docs__find__page" || calls[1].Name != "browser__click" || calls[2].Name != "browser__click" {
		t.Fatal(calls)
	}
	msg := llm.Assistant("", calls[0], calls[1])
	if err := restore(&msg); err != nil {
		t.Fatal(err)
	}
	if got := msg.Calls(); got[0].Name != "mcp.docs.find__page" || got[0].NameInferred || got[1].Name != "browser.click" || !got[1].NameInferred {
		t.Fatal(got)
	}
	request.ToolChoice = llm.ToolChoice{Mode: "tool", Name: "browser.click"}
	if _, _, err := encodeToolNames(request); err == nil {
		t.Fatal("history-only tool accepted as a forced choice")
	}
}

func TestRestoreUndeclaredToolWireNames(t *testing.T) {
	_, restore, err := encodeToolNames(llm.Request{Tools: []llm.Tool{{Name: "browser.open"}, {Name: "connector.search"}}})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, want string
		inferred   bool
	}{
		{"browser_open", "browser_open", false},
		{"browser__click", "browser.click", true},
		{"browser__open", "browser.open", false},
		{"connector__search", "connector.search", false},
		{"app__build", "app.build", true},
		{"bing__web__search", "bing.web.search", true},
		{"browser__browser__report", "browser.browser.report", true},
		{"mcp.docs.find__page", "mcp.docs.find__page", false},
	} {
		msg := llm.Assistant("", llm.ToolCall{Name: tc.name})
		if err := restore(&msg); err != nil {
			t.Fatal(err)
		}
		if got := msg.Calls()[0]; got.Name != tc.want || got.NameInferred != tc.inferred {
			t.Errorf("restore(%q) = %+v, want name %q inferred=%v", tc.name, got, tc.want, tc.inferred)
		}
	}
}
