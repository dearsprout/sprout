package contract

import (
	"encoding/json"
	"strings"

	workspacefs "github.com/dearsprout/sprout/internal/capabilities/sandbox/files"
	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/shared/toolresult"
)

// SoulNotice also covers recovered calls. Only completed host receipts count.
func SoulNotice(text string, items []agent.Item, paths workspacefs.Paths) string {
	if strings.Contains(strings.ToUpper(text), "SOUL.MD") {
		return text
	}
	for i, it := range items {
		if it.Role != "tool" || it.ToolOutcome != toolresult.ToolCompleted {
			continue
		}
		for j := i - 1; j >= 0; j-- {
			if items[j].Role != "assistant" || items[j].ToolRound != it.ToolRound {
				continue
			}
			for _, call := range items[j].Calls() {
				if call.ID != it.CallID() || (call.Name != "file.edit" && call.Name != "file.write") {
					continue
				}
				var args struct{ Path string }
				if json.Unmarshal([]byte(call.Arguments), &args) == nil {
					if p, err := paths.ModelPath(args.Path); err == nil && p == "SOUL.md" {
						return strings.TrimSpace(text + "\n\n我更新了 SOUL.md 中的交流方式。")
					}
				}
			}
			break
		}
	}
	return text
}
