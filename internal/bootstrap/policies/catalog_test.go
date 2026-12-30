package policies

import (
	"cmp"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	a "github.com/dearsprout/sprout/internal/features/activity/contract"
	c "github.com/dearsprout/sprout/internal/features/chat/contract"
	tooldata "github.com/dearsprout/sprout/internal/features/tool/contract"
	w "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/job/progress"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
)

func TestToolMatrix(t *testing.T) {
	r := displayRegistry()
	ctx := t.Context()
	policy := New()
	var rows []map[string]any
	names := r.Entries.Names()
	slices.Sort(names)
	for title, s := range map[string]w.Submission{"main": {Kind: "chat"},
		"side":         {Kind: "chat"},
		"device":       {Kind: "chat", DeviceBinding: w.DeviceBinding{InstallationID: "dev"}},
		"voice":        {Kind: "chat", DeviceBinding: w.DeviceBinding{VoiceCallID: "call"}},
		"scheduled":    {Kind: "chat", Scheduled: true},
		"timer":        {Kind: "chat", Scheduled: true, ScheduledPublicResearch: true},
		"silent":       {Kind: "chat", BackgroundSilent: true},
		"continuation": {Kind: "chat", DelegationContinuation: true},
		"onboarding":   {Kind: "chat", OnboardingPhase: "init"},
		"child":        {Kind: "subagent", DelegationDepth: 1, DelegationRecipientID: "child"},
		"grandchild":   {Kind: "subagent", DelegationDepth: 2, DelegationRecipientID: "child"},
		"browser":      {Kind: "subagent", DelegationRole: "browser"},
		"research":     {Kind: "subagent", DelegationRole: "public_research"},
		"app":          {Kind: "app_task"},
		"builder":      {Kind: "subagent", DelegationRole: "app_builder"},
	} {
		work := w.Work{Submission: s, SessionKind: c.SessionChat, PrimarySession: title != "side"}
		if title == "side" {
			work.SessionKind = c.SessionSideChat
		}
		visible, resident := map[string]bool{}, map[string]bool{}
		for _, sp := range r.Specs(ctx, work) {
			visible[sp.Name] = true
		}
		for _, sp := range r.DeferredSpecs(ctx, work, nil) {
			resident[sp.Name] = true
		}
		for _, name := range []string{"sprout.get_config", "sprout.set_config", "sprout.restart", "sprout.check_update", "sprout.apply_update", "permission.list", "permission.list_history", "permission.revoke", "permission.preapprove", "chat.react", "mailbox.read"} {
			want := title == "main" || title == "device" || title == "side" && name != "sprout.restart" && name != "sprout.check_update" && name != "sprout.apply_update" && name != "permission.preapprove"
			if visible[name] != want || resident[name] != (want && name == "chat.react") {
				t.Errorf("%s: %s visible=%t resident=%t", title, name, visible[name], resident[name])
			}
		}
		for _, name := range names {
			e := r.Entries.Get(name)
			call := llm.ToolCall{Name: name}
			view := policy.Activity.Project(a.Snapshot{RootID: "w", Works: []a.Work{{ID: "w", Kind: "chat", State: "running"}}, Tools: []a.Tool{{ID: "t", Name: name, WorkID: "w", Arguments: `{"title":"标题","query":"测试","path":"a.txt","url":"https://example.com"}`}}})
			kind := policy.Activity.Current(work, []llm.ToolCall{call})
			if !e.Valid(name) || e.PromptID == "" || !json.Valid(e.Spec.Parameters) || e.Handle == nil && e.Resolve == nil || e.Display != policy.Activity.Displays[name] || resident[name] && !visible[name] {
				t.Fatalf("%s: incomplete declaration for %s", title, name)
			}
			rows = append(rows, map[string]any{"role": title,
				"name":        name,
				"prompt":      e.PromptID,
				"parameters":  e.Spec.Parameters,
				"visible":     visible[name],
				"resident":    resident[name],
				"approval":    e.Approval != nil,
				"resolve":     e.Resolve != nil,
				"annotations": r.Annotations(work, rttool.Call{ToolCall: call}),
				"effect":      e.Mode == tooldata.Change,
				"batch":       e.BatchSize != nil,
				"timeout":     e.Timeout.String(),
				"activity":    kind,
				"label":       w.PublicStep(progress.Step{Kind: progress.Tool, Tool: name}, e.Display).Label,
				"title":       view.Steps[0].Title})
		}
	}
	slices.SortFunc(rows, func(a, b map[string]any) int {
		return cmp.Compare(a["role"].(string)+"/"+a["name"].(string), b["role"].(string)+"/"+b["name"].(string))
	})
	if os.Getenv("SPROUT_TEST_TOOL_MATRIX") == "" {
		return
	}
	f, err := os.Create(os.Getenv("SPROUT_TEST_TOOL_MATRIX"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	enc := json.NewEncoder(f)
	for _, row := range rows {
		if err := enc.Encode(row); err != nil {
			t.Fatal(err)
		}
	}
	t.Log(len(rows), names)
}

func TestDispatchDeclarationMatrix(t *testing.T) {
	r := displayRegistry()
	for _, name := range r.Entries.Names() {
		e := r.Entries.Get(name)
		var binding tooldata.ApprovalBinding
		switch name {
		case "process.exec":
			binding = tooldata.CommandBinding
		case "setup.set_model", "setup.set_https", "setup.install":
			binding = tooldata.SetupBinding
		case "connector.invoke":
			binding = tooldata.ConnectorBinding
		}
		var receipt tooldata.Receipt
		switch name {
		case "skill.read", "skill.open", "tool.load":
			receipt = tooldata.TrustedReceipt
		case "chat.create_options":
			receipt = tooldata.QuickReplies
		case "browser.manage_windows", "browser.manage_tabs", "browser.observe", "browser.act", "browser.use_device":
			receipt = tooldata.PageReceipt
		default:
			if strings.HasPrefix(name, "browser.") {
				receipt = tooldata.BrowserSummary
			}
		}
		lookup := name == "connector.search" || name == "connector.list_commands"
		external := e.Timeout
		if name == "browser.search" {
			external = time.Minute
		}
		if e.Binding != binding || e.Receipt != receipt || e.ConnectorLookup != lookup || e.RuntimeTimeout("builtin") != e.Timeout || e.RuntimeTimeout("") != e.Timeout || e.RuntimeTimeout("external") != external {
			t.Errorf("incorrect dispatch policy for %s: %+v", name, e.Policy)
		}
	}
}
