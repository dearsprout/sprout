package delegation

import (
	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
)

// InheritableMessages captures the model-visible conversation at dispatch.
// Only completed call/output pairs travel to another agent. Pending operations
// remain owned by the parent and must never execute a second time in a child.
func InheritableMessages(messages []runagent.Item) []runagent.Item {
	type key struct {
		id    string
		round int
	}
	replies := map[key]bool{}
	for _, m := range messages {
		if m.Role == "tool" {
			replies[key{m.CallID(), m.ToolRound}] = true
		}
	}
	calls := map[key]bool{}
	result := make([]runagent.Item, 0, len(messages))
	for _, m := range messages {
		// Provider-specific reasoning is not a portable child instruction.
		if m.Role == "assistant" {
			complete := make([]rttool.Call, 0, len(m.Calls()))
			for _, call := range m.Calls() {
				k := key{call.ID, call.Step}
				if replies[k] {
					complete = append(complete, call)
					calls[k] = true
				}
			}
			m.Message = runagent.Assistant(m.Text(), complete...).Message
			if m.Text() == "" && len(m.Calls()) == 0 && len(m.Images) == 0 {
				continue
			}
		}
		if m.Role == "tool" && !calls[key{m.CallID(), m.ToolRound}] {
			continue
		}
		result = append(result, m)
	}
	return result
}
