package roles

import (
	"encoding/json"
	"slices"
	"strings"

	browserdata "github.com/dearsprout/sprout/internal/features/browser/contract"
	assistantdata "github.com/dearsprout/sprout/internal/features/roles/contract"
	"github.com/dearsprout/sprout/internal/features/tool/discovery"
	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
)

// Build an evidence-only request, without earlier schemas, calls, or obsolete
// instructions to continue exploring. Preserve failures as well as successes.
func SummaryEvidence(messages []runagent.Item) []runagent.Item {
	if len(messages) == 0 {
		return nil
	}
	start := -1
	for i, m := range messages {
		if m.Source == "user" {
			start = i
		}
	}
	type evidence struct{ Tool, Outcome, Content string }
	items := []evidence{}
	calls := map[string]string{}
	budget := 48 << 10
	for _, m := range messages[max(start, 0):] {
		for _, c := range m.Calls() {
			calls[c.ID] = c.Name
		}
		if m.Role != "tool" {
			continue
		}
		name := calls[m.CallID()]
		if name == "" || name == discovery.LoadToolNamespace {
			continue
		}
		body := m.Text()
		if m.LoadedNamespace != "" {
			// The error contains a schema for a retry that is no longer possible.
			body = "本次调用未执行"
		}
		if browserdata.IsPageTool(name) {
			var v struct {
				Page  json.RawMessage `json:"page"`
				Error string          `json:"error"`
			}
			if json.Unmarshal([]byte(body), &v) == nil {
				if len(v.Page) > 0 && string(v.Page) != "null" {
					body = string(v.Page)
				} else if v.Error != "" {
					body = v.Error
				} else {
					continue
				}
			}
		}
		if budget <= 0 {
			break
		}
		body = assistantdata.Trim(body, min(budget, 12<<10))
		budget -= len(body)
		items = append(items, evidence{name, string(m.ToolOutcome), body})
	}
	raw, _ := json.Marshal(items)
	var context []runagent.Item
	if start > 0 {
		if history := summaryHistory(messages[:start]); len(history) != 0 {
			data, _ := json.Marshal(history)
			context = append(context, runagent.Text("system", "历史对话（仅作背景）\n"+string(data)).WithQuoted(true))
		}
	}
	context = append(context, runagent.Text("system", string(raw)).WithQuoted(true))
	if start >= 0 {
		current := messages[start]
		current.SetText("当前用户消息（只回答这一条）\n" + assistantdata.Trim(current.Text(), 8<<10))
		context = append(context, current)
	}
	return context
}

type summaryTurn struct {
	User      string `json:"user"`
	Assistant string `json:"assistant,omitempty"`
}

// Select recent turns together so an excerpt never presents an answered
// question as a new request. Omit tool calls, reasoning and host instructions.
func summaryHistory(messages []runagent.Item) []summaryTurn {
	var turns []summaryTurn
	budget := 8 << 10
	answer := ""
	for i := len(messages) - 1; i >= 0 && len(turns) < 8 && budget > 0; i-- {
		m := messages[i]
		switch {
		case m.Role == "assistant" && !m.Quoted && len(m.Calls()) == 0 && answer == "":
			answer = assistantdata.Trim(m.Text(), 768)
		case m.Source == "user":
			turn := summaryTurn{User: assistantdata.Trim(m.Text(), 1024), Assistant: answer}
			budget -= len(turn.User) + len(turn.Assistant)
			if budget < 0 {
				break
			}
			turns = append(turns, turn)
			answer = ""
		}
	}
	slices.Reverse(turns)
	return turns
}

func VisibleEffects(effectsIn []string) (effects []string, browser bool) {
	for _, effect := range effectsIn {
		name, _, _ := strings.Cut(effect, " ")
		if browserdata.IsPageTool(name) || name == "browser.browse" || name == "browser.report" {
			browser = true
			continue
		}
		effects = append(effects, effect)
	}
	return
}
