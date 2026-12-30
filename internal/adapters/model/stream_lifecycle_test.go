package model

import (
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"strings"
	"testing"
)

func TestResponsesOutputItemsAndThinkingIsolation(t *testing.T) {
	wire := []string{
		`{"type":"response.reasoning_summary_text.delta","delta":"private"}`,
		`{"type":"response.output_text.delta","item_id":"a","output_index":0,"delta":"first"}`,
		`{"type":"response.output_text.delta","item_id":"b","output_index":1,"delta":"second"}`,
		`{"type":"response.output_item.done","output_index":0,"item":{"id":"a","type":"message"}}`,
		`{"type":"response.output_item.done","output_index":1,"item":{"id":"b","type":"message"}}`,
		`{"type":"response.completed","response":{"status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"firstsecond"}]}]}}`,
	}
	var events []llm.StreamEvent
	input := "data: " + strings.Join(wire, "\n\ndata: ") + "\n\n"
	_, err := readResponsesStream(strings.NewReader(input), func(e llm.StreamEvent) error { events = append(events, e); return nil })
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 4 {
		t.Fatalf("events=%+v", events)
	}
	for i, want := range []llm.StreamEventKind{llm.TextDelta, llm.TextDelta, llm.ItemCompleted, llm.ItemCompleted} {
		if events[i].Kind != want || events[i].ItemID != []string{"a", "b", "a", "b"}[i] {
			t.Fatalf("events=%+v", events)
		}
	}
}

func TestChatIntermediateTextEndsAtToolTurn(t *testing.T) {
	input := "data: " + `{"choices":[{"delta":{"reasoning_content":"thinking"}}]}` + "\n\ndata: " + `{"choices":[{"delta":{"content":"Let me look that up"}}]}` + "\n\ndata: " + `{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call","function":{"name":"browser.search","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}` + "\n\n"
	var events []llm.StreamEvent
	reply, err := readChatStream(strings.NewReader(input), func(e llm.StreamEvent) error { events = append(events, e); return nil })
	if err != nil {
		t.Fatal(err)
	}
	if len(reply.Message.Calls()) != 1 || len(events) != 2 || events[0].Kind != llm.TextDelta || events[1].Kind != llm.ItemCompleted || events[0].ItemID != events[1].ItemID {
		t.Fatalf("reply=%+v events=%+v", reply, events)
	}
}

func TestResponsesLateItemIDKeepsOutputIdentity(t *testing.T) {
	wire := "data: " + `{"type":"response.output_text.delta","output_index":2,"delta":"hello"}` + "\n\ndata: " + `{"type":"response.output_item.done","output_index":2,"item":{"id":"native-id"}}` + "\n\ndata: " + `{"type":"response.completed","response":{"status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"hello"}]}]}}` + "\n\n"
	var events []llm.StreamEvent
	_, err := readResponsesStream(strings.NewReader(wire), func(e llm.StreamEvent) error { events = append(events, e); return nil })
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 2 || events[0].ItemID != events[1].ItemID || events[1].Kind != llm.ItemCompleted {
		t.Fatalf("events=%+v", events)
	}
}
