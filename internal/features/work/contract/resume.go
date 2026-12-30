package contract

import (
	"context"
	"encoding/json"
	"slices"
	"strings"

	"github.com/dearsprout/sprout/internal/runtime/agent"
	record "github.com/dearsprout/sprout/internal/shared/record"
)

type runReader interface {
	WorkByID(context.Context, string, string) (Work, error)
}

// ResumeContext reads outside the admission transaction. Skip runs cancelled before
// their first checkpoint. Older extracts are flattened, never nested.
func ResumeContext(ctx context.Context, store runReader, work Work, diagnostics json.RawMessage) (agent.Item, error) {
	var turns []excerpt
	if report := auditExcerpt(diagnostics); report != "" {
		turns = append(turns, excerpt{Role: "audit", Text: report})
	}
	for id, n := work.PreviousRunID, 0; id != "" && n < 16; n++ {
		old, err := store.WorkByID(ctx, work.SessionID, id)
		if err != nil {
			return agent.Item{}, err
		}
		if old.Kind != KindSubagent || old.TaskID() != work.TaskID() || old.DelegationRole != work.DelegationRole {
			return agent.Item{}, record.ErrNotFound
		}
		turns = append(turns, excerpt{Role: "user", Text: old.Text})
		if old.Resume != nil && len(old.Resume.Items) > 0 {
			turns = append(turns, runExcerpts(old)...)
			break
		}
		if old.Result != "" {
			turns = append(turns, excerpt{Role: "assistant", Text: old.Result})
		}
		id = old.PreviousRunID
	}
	return quotedExtract(turns), nil
}

type taskMemory struct {
	Turns []excerpt `json:"task_history"`
}

func runExcerpts(old Work) []excerpt {
	var users, decisions, attempts, earlier []excerpt
	var audit string
	var tools = map[string]string{}
	items := old.Resume.Items
	// Exclude the inherited conversation: it is independently scoped anew.
	if old.InheritedContext != "" {
		var inherited []agent.Item
		if json.Unmarshal([]byte(old.InheritedContext), &inherited) == nil {
			// Keep only the initiating user's words, without attachments, quotes or URLs from the tool ledger.
			for _, it := range slices.Backward(inherited) {
				if it.Source == "user" && !it.Quoted {
					text := it.Text()
					for _, quote := range it.QuotedData {
						text = strings.ReplaceAll(text, quote, "")
					}
					users = append(users, excerpt{Role: "user", Text: strings.TrimSpace(text)})
					break
				}
			}
			items = slices.DeleteFunc(slices.Clone(items), func(it agent.Item) bool { return it.Seq > 0 && it.Seq <= int64(len(inherited)) })
		}
	}
	for _, it := range items {
		switch {
		case it.Source == "external" && it.Quoted:
			var prior taskMemory
			if json.Unmarshal([]byte(it.Text()), &prior) == nil {
				earlier = prior.Turns
			}
		case it.Source == "user" && !it.Quoted:
			text := it.Text()
			if old.DelegationRole == DelegationAppBuilder {
				var data struct {
					Updated struct{ Request string } `json:"updated_brief"`
				}
				if json.Unmarshal([]byte(text), &data) != nil {
					continue
				}
				text = data.Updated.Request
			}
			if text != "" && text != old.Text {
				users = append(users, excerpt{Role: "user", Text: text})
			}
		case it.Role == "assistant":
			if text := strings.TrimSpace(it.Text()); text != "" {
				decisions = append(decisions, excerpt{Role: "assistant", Text: text})
			}
			for _, call := range it.Calls() {
				tools[call.ID] = call.Name
			}
		case it.Role == "tool":
			name := tools[it.CallID()]
			if name == "app_builder.audit" {
				if report := auditExcerpt([]byte(it.Text())); report != "" {
					audit = report
				}
			} else if name != "" && name != "file.read" {
				attempts = append(attempts, excerpt{Role: "tool", Tools: []string{name}, Text: string(it.ToolOutcome)})
			}
		}
	}
	var out []excerpt
	if audit != "" {
		out = append(out, excerpt{Role: "audit", Text: audit})
	}
	if old.Result != "" {
		out = append(out, excerpt{Role: "result", Text: old.Result})
	}
	for _, group := range [][]excerpt{users, decisions, attempts} {
		slices.Reverse(group)
	}
	out = append(out, users[:min(4, len(users))]...)
	out = append(out, decisions[:min(6, len(decisions))]...)
	out = append(out, attempts[:min(12, len(attempts))]...)
	out = append(out, earlier...)
	out = append(out, decisions[min(6, len(decisions)):]...)
	return out
}

// Accept only the diagnostic fields, never viewport data, sample queries or media.
func auditExcerpt(data []byte) string {
	var report struct {
		Errors  []string `json:"errors,omitempty"`
		Hint    string   `json:"hint,omitempty"`
		Visual  string   `json:"visual,omitempty"`
		Reviews map[string]struct {
			Status string   `json:"status"`
			Issues []string `json:"issues"`
		} `json:"reviews,omitempty"`
	}
	if len(data) == 0 || json.Unmarshal(data, &report) != nil {
		return ""
	}
	raw, _ := json.Marshal(report)
	if string(raw) == "{}" {
		return ""
	}
	return string(raw)
}

func quotedExtract(turns []excerpt) agent.Item {
	var memory taskMemory
	seen := map[string]bool{}
	available := SummaryBudget - 32
	hasAudit := false
	for _, t := range turns {
		if t.Role == "audit" && hasAudit {
			continue
		}
		limit := maxExcerpt
		if t.Role == "audit" || t.Role == "user" {
			limit = 2048
		}
		t.Text = shorter(t.Text, limit)
		raw, _ := json.Marshal(t)
		if len(raw)+1 > available || seen[string(raw)] {
			continue
		}
		seen[string(raw)] = true
		hasAudit = hasAudit || t.Role == "audit"
		available -= len(raw) + 1
		memory.Turns = append(memory.Turns, t)
	}
	data, _ := json.Marshal(memory)
	item := agent.Text("external", string(data)).WithQuoted(true)
	item.Retain = true
	return item
}
