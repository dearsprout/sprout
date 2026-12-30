package contract

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"

	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
)

func TestHistoryPreservesRecentWindowAndBoundsOlderExtract(t *testing.T) {
	messages := make([]runagent.Item, 0, 60)
	sample := strings.Repeat("持续行动和消息线索 🧾 ", 200)
	for i := range 60 {
		role := "user"
		if i%2 == 1 {
			role = "assistant"
		}
		messages = append(messages, runagent.Text(runagent.Source(role), fmt.Sprintf("begin %d %s end %d", i, sample, i)))
	}
	got := History(messages)
	if len(got) != RecentMessages+1 || !reflect.DeepEqual(got[1:], messages[len(messages)-RecentMessages:]) {
		t.Fatal("the recent messages, including long text, changed")
	}
	summary := got[0].Text()
	if len(summary) > SummaryBudget || !utf8.ValidString(summary) {
		t.Fatalf("invalid extract (length=%d)", len(summary))
	}
	var extracted []excerpt
	if err := json.Unmarshal([]byte(strings.TrimPrefix(summary, summaryHeader)), &extracted); err != nil {
		t.Fatal(err)
	}
	mostRecentOld := extracted[len(extracted)-1]
	if mostRecentOld.Role != "assistant" || !strings.Contains(mostRecentOld.Text, "begin 47") ||
		!strings.Contains(mostRecentOld.Text, "end 47") || !strings.Contains(mostRecentOld.Text, "…") {
		t.Fatalf("old excerpt did not preserve its role and text boundaries: %+v", mostRecentOld)
	}
	if !reflect.DeepEqual(got, History(messages)) || !strings.Contains(messages[47].Text(), sample) {
		t.Fatal("compaction changed its input or was nondeterministic")
	}
}

func TestHistoryKeepsToolBatchTogether(t *testing.T) {
	calls := []rttool.Call{rttool.Call{ToolCall: llm.ToolCall{Arguments: `{"id":"a"}`, ID: "tool-1", Name: "cron.get"}}}
	old := runagent.Text("user", "Initial task")
	in := []runagent.Item{
		old,
		runagent.Assistant("", calls...),
		runagent.ToolResult("tool-1", 0, "", "unchanged tool result"),
	}
	for range RecentMessages - 1 {
		in = append(in, runagent.Text("model", "text"))
	}
	got := History(in)
	if got[0].Role != "assistant" || !strings.Contains(got[0].Text(), old.Text()) {
		t.Fatalf("older content not represented: %+v", got[0])
	}
	if !reflect.DeepEqual(got[1:], in[1:]) {
		t.Fatalf("tool declaration and its result must stay together, got %+v", got)
	}
}
