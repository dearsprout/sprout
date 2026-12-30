package tools

import (
	"context"
	"encoding/json"
	"github.com/dearsprout/sprout/internal/shared/redact"
	"net/url"
	"strings"

	b "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
	assistantdata "github.com/dearsprout/sprout/internal/features/roles/contract"
	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
	p "github.com/dearsprout/sprout/internal/security/review/permission"
	"github.com/dearsprout/sprout/internal/shared/dom"
	"github.com/dearsprout/sprout/internal/shared/toolresult"
)

func approvedTargetAt(a p.Action, index int) *dom.PreparedTarget {
	if index >= len(a.Targets) || a.Targets[index].Signature == "" {
		return nil
	}
	return &a.Targets[index]
}

// Review only needs destination identity, not tokens or private query values.
func ReviewURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return ""
	}
	u.User = nil
	u.RawQuery = ""
	u.ForceQuery = false
	u.Fragment = ""
	u.RawFragment = ""
	return u.String()
}

// Only the host-produced page envelope from successful browser observations is
// used. We do not recursively mine page text or model-authored claims as proof.
func AddObservedNavigationContext(ctx context.Context, target string, out *p.WebsiteContext) {
	messages, _ := ctx.Value(assistantdata.TranscriptKey{}).([]runagent.Item)
	names := map[string]string{}
	for _, m := range messages {
		for _, call := range m.Calls() {
			names[call.ID] = call.Name
		}
	}
	for i := len(messages) - 1; i >= 0; i-- {
		m := messages[i]
		if m.Role != "tool" || m.ToolOutcome != toolresult.ToolCompleted {
			continue
		}
		if names[m.CallID()] != "browser.observe" && names[m.CallID()] != "browser.act" && names[m.CallID()] != "browser.manage_tabs" {
			continue
		}
		var envelope struct {
			Page *b.Page `json:"page"`
		}
		if json.Unmarshal([]byte(m.Text()), &envelope) != nil || envelope.Page == nil {
			continue
		}
		for _, el := range envelope.Page.Elements {
			if el.Href == target {
				out.PageURL = ReviewURL(envelope.Page.URL)
				out.PageTitle = envelope.Page.Title
				out.LinkText = el.Name
				return
			}
		}
	}
}

// No input value, free-form intent or unobserved control can establish the
// target. An unresolved action makes the entire batch screen-only.
func screenTarget(target dom.PreparedTarget, e dom.ActionEvidence) bool {
	if target.Signature == "" || e.HasSensitiveFields || e.InputType == "password" || e.InputType == "file" || p.RequiresScreen(strings.Join([]string{e.Text, e.AriaLabel, e.Placeholder, e.InputType, e.ID, e.Name, e.Href, e.FormAction}, " ")) {
		return true
	}
	switch e.Classification {
	case "ordinary":
		return false
	case "review":
		return e.Reason == "unrecognized_script_control" || e.Reason == "unrecognized_search_form" || e.Reason == "" || e.Reason == "invalid_form" || e.Reason == "invalid_link"
	case "sensitive":
		return !e.Visible || e.Disabled || strings.TrimSpace(e.Text+e.AriaLabel+e.Placeholder) == "" || e.Reason == "sensitive_control"
	default:
		return true
	}
}

func describeBatch(a *p.Action, steps []b.Step) {
	if !a.Sensitive || a.ScreenOnly {
		return
	}
	operations := make([]map[string]any, 0, len(steps))
	for i, s := range steps {
		row := map[string]any{"kind": s.Kind}
		if stepAccess(s) == BrowserInput {
			if i >= len(a.Targets) || a.Targets[i].Signature == "" {
				a.ScreenOnly = true
				return
			}
			e := a.Targets[i].Evidence
			e.FormAction, e.Href = ReviewURL(e.FormAction), ReviewURL(e.Href)
			row["target"] = e
			row["text"], row["value"], row["checked"], row["key"] = redact.Text(s.Text), redact.Text(s.Value), s.Checked, s.Key
			row["mode"], row["count"], row["button"], row["modifiers"] = s.Mode, s.Count, s.Button, s.Modifiers
		}
		if s.URL != "" {
			row["url"] = ReviewURL(s.URL)
		}
		operations = append(operations, row)
	}
	raw, _ := json.Marshal(map[string]any{"origin": a.Origin, "page": a.ReviewContext, "actions": operations})
	a.Operation = string(raw)
}
