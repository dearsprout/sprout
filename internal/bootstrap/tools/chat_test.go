package tools

import (
	"encoding/json"
	"strings"
	"testing"

	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
)

func TestQuickReplyToolValidatesBoundedPlainText(t *testing.T) {
	registry := New(nil, nil, nil, nil, nil, nil)
	work := workdata.Work{Submission: workdata.Submission{Kind: "chat"}}
	call := rttool.Call{ToolCall: llm.ToolCall{Name: chatdata.OfferQuickReplies}}
	for _, input := range []string{
		`{"options":["Only one"]}`,
		`{"options":["1","2","3","4","5"]}`,
		`{"options":["one",null]}`,
		`{"options":["one"," one "]}`,
		`{"options":["one","another\nline"]}`,
		`{"options":["one","a\u0000b"]}`,
	} {
		call.Arguments = input
		if result := registry.Execute(t.Context(), work, call); !strings.Contains(result, `"error"`) {
			t.Fatalf("invalid input %s accepted: %s", input, result)
		}
	}
	call.Arguments = `{"options":["  Monday  ","Friday"]}`
	result := registry.Execute(t.Context(), work, call)
	var found chatdata.QuickReplies
	if err := json.Unmarshal([]byte(result), &found); err != nil || len(found.Options) != 2 ||
		found.Options[0].Text != "Monday" || found.Options[1].Text != "Friday" || found.Options[0].ID == found.Options[1].ID {
		t.Fatalf("quick replies = %s (err %v)", result, err)
	}
	work.Kind = "subagent"
	if result := registry.Execute(t.Context(), work, call); !strings.Contains(result, "unavailable") {
		t.Fatalf("subagent published quick replies: %s", result)
	}
}
