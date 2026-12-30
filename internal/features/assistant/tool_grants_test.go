package assistant

import (
	"testing"

	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/runtime/tool"
)

func TestToolGrantRequiresExactFlag(t *testing.T) {
	d := Definition{Agent: agent.Agent{Tools: []string{"artifact.write"}}, RequiredToolFlags: map[string]string{"artifact.write": "no_overwrite"}}
	for _, args := range []string{`{}`, `{"no_overwrite":false}`, `{"NO_OVERWRITE":true}`, `{"no_overwrite":"true"}`, `{"no_overwrite":true}`} {
		c := tool.Call{ToolCall: llm.ToolCall{Name: "artifact.write", Arguments: args}}
		if d.permits(c) != (args == `{"no_overwrite":true}`) {
			t.Fatalf("incorrect grant for %s", args)
		}
	}
}
