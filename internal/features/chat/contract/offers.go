package contract

import (
	"encoding/json"

	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/shared/toolresult"
)

func OfferedReplies(items []agent.Item) []QuickReplyOption {
	for i := len(items) - 1; i >= 0; i-- {
		it := items[i]
		if it.Source == "user" {
			break
		}
		if it.Role != "tool" || it.ToolOutcome != toolresult.ToolCompleted {
			continue
		}
		var q QuickReplies
		if json.Unmarshal([]byte(it.Text()), &q) != nil || len(q.Options) == 0 {
			continue
		}
		for _, m := range items[:i] {
			for _, c := range m.Calls() {
				if c.Name == OfferQuickReplies && c.ID == it.CallID() && c.Step == it.ToolRound {
					return q.Options
				}
			}
		}
	}
	return nil
}
