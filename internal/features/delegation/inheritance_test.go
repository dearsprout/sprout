package delegation

import (
	"testing"

	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
	"github.com/dearsprout/sprout/internal/shared/toolresult"
)

func TestInheritableMessagesExcludePendingAndProviderState(t *testing.T) {
	messages := []runagent.Item{
		runagent.Text("user", "Original task").WithSourceURLs([]string{"https://example.org"}),
		runagent.Assistant("", []rttool.Call{rttool.Call{ToolCall: llm.ToolCall{ID: "read", Name: "browser.search"}, Step: 1}, rttool.Call{ToolCall: llm.ToolCall{ID: "spawn", Name: "subagent.spawn"}, Step: 1}}...).WithReasoning("private provider reasoning"),
		runagent.ToolResult("read", 1, toolresult.ToolCompleted, "Evidence"),
		runagent.ToolResult("orphan", 0, "", "not paired"),
		runagent.Assistant("", []rttool.Call{rttool.Call{ToolCall: llm.ToolCall{ID: "read", Name: "browser.search"}, Step: 2}}...),
	}
	got := InheritableMessages(messages)
	if len(got) != 3 || len(got[1].Calls()) != 1 || got[1].Calls()[0].ID != "read" || got[1].Reasoning() != "" || got[2].Text() != "Evidence" {
		t.Fatalf("snapshot = %+v", got)
	}
	if len(messages[1].Calls()) != 2 || messages[1].Reasoning() == "" {
		t.Fatal("parent checkpoint mutated")
	}
	if len(got[0].SourceURLs) != 1 {
		t.Fatal("host sources lost")
	}
}
