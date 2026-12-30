package tools

import (
	"context"
	"slices"
	"strings"
	"testing"

	b "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
	browserdata "github.com/dearsprout/sprout/internal/features/browser/contract"
	role "github.com/dearsprout/sprout/internal/features/roles/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/runtime/tool"
	p "github.com/dearsprout/sprout/internal/security/review/permission"
	"github.com/dearsprout/sprout/internal/shared/record"
	"github.com/dearsprout/sprout/internal/shared/toolresult"
)

type phoneBrowser struct {
	browserdata.Browser
	window  b.Snapshot
	actions []b.Action
}

func (*phoneBrowser) Available() bool { return false }
func (m *phoneBrowser) Get(_ context.Context, session, id string) (b.Snapshot, error) {
	if session != m.window.SessionID || id != m.window.ID {
		return b.Snapshot{}, record.ErrNotFound
	}
	return m.window, nil
}
func (m *phoneBrowser) List(_ context.Context, session string) (b.List, error) {
	if session != m.window.SessionID {
		return b.List{}, nil
	}
	return b.List{Runs: []b.Snapshot{m.window}}, nil
}
func (m *phoneBrowser) Act(ctx context.Context, session, id string, _ b.Controller, action b.Action) (b.Result, error) {
	m.actions = append(m.actions, action)
	run, err := m.Get(ctx, session, id)
	return b.Result{Run: run, Page: &b.Page{URL: "https://phone.example", Truncated: true, Elements: []b.Element{{Ref: "e1", Role: "textbox", Name: "搜索"}}}}, err
}

func phoneFixture() (*phoneBrowser, workdata.Work) {
	return &phoneBrowser{window: b.Snapshot{
		Run: b.Run{SessionID: "s", ID: "w", Runtime: "device", DeviceID: "private-installation", Title: "private title", URL: "https://phone.example/private",
			WorkID: "old", WorkStatus: "completed", Status: b.Ready, Controller: b.Assistant, Revision: 5},
		DeviceLease: "active", Availability: "online", OpeningURL: "https://phone.example/private?token=private", Tabs: []b.Tab{{Title: "private tab"}},
	}}, workdata.Work{Submission: workdata.Submission{Kind: "chat", SessionID: "s", ID: "now"}}
}

func phoneCall(args string) tool.Call {
	return tool.Call{ToolCall: llm.ToolCall{Name: "browser.use_device", ID: "call", Arguments: args}, Step: 1}
}

func TestDeviceToolVisibilityAndBinding(t *testing.T) {
	manager, chat := phoneFixture()
	reg := New(nil, nil, nil, nil, manager, nil)
	call := phoneCall(`{"action":"observe"}`)
	visible := func(w workdata.Work, loaded ...string) bool {
		return slices.ContainsFunc(reg.DeferredSpecs(t.Context(), w, loaded), func(s llm.Tool) bool { return s.Name == call.Name })
	}
	voice := chat
	voice.VoiceCallID = "voice"
	for _, w := range []workdata.Work{chat, voice} {
		if visible(w) || !visible(w, "browser") {
			t.Fatal("wrong deferred visibility", w.ID)
		}
		a, needed, err := reg.ApprovalFor(t.Context(), w, 1, call)
		if err != nil || !needed || a.WindowID != "w" || a.WindowRevision != 5 || !a.Observe || a.Origin != "https://phone.example" {
			t.Fatal(a, err)
		}
		out := reg.ExecuteAuthorized(t.Context(), w, call, a)
		if out.Outcome != toolresult.ToolCompleted || !strings.Contains(out.Content, "搜索") || strings.Contains(out.Content, "private") || len(out.Images) > 0 {
			t.Fatal(out)
		}
		got := manager.actions[len(manager.actions)-1]
		if got.Kind != "observe" || got.Observation != nil || got.DispatchID != (role.Invocation{Work: w, Call: call}).EffectID() || got.ExpectedRevision != 5 {
			t.Fatal(got)
		}
	}
	manager.actions = nil
	for _, w := range []workdata.Work{
		{Submission: workdata.Submission{Kind: "subagent", DelegationRole: workdata.DelegationBrowser}},
		{Submission: workdata.Submission{Kind: "subagent"}},
		{Submission: workdata.Submission{Kind: "chat", Scheduled: true}},
		{Submission: workdata.Submission{Kind: "chat", BackgroundSilent: true}},
		{Submission: chat.Submission, Background: true},
		{Submission: workdata.Submission{Kind: "chat", DelegationContinuation: true}},
	} {
		if visible(w, "browser") {
			t.Fatal("device tool advertised outside chat", w.Kind)
		}
		if _, needed, err := reg.ApprovalFor(t.Context(), w, 1, call); needed || err != nil {
			t.Fatal("unauthorized preflight", err)
		}
		if out := reg.ExecuteAuthorized(t.Context(), w, call, p.Action{}); out.Outcome != toolresult.ToolNotDispatched {
			t.Fatal(out)
		}
	}
	for _, raw := range []string{
		`{"action":"observe","image":{"source":{"result_id":"r"}}}`, `{"action":"observe","view":"text"}`, `{"action":"observe","query":"secret"}`,
		`{"action":"observe","fields":["text"]}`, `{"action":"observe","ref":"e1"}`, `{"action":"click"}`, `{"action":"type","ref":"e1"}`, `{"action":"close"}`,
	} {
		if out := reg.ExecuteAuthorized(t.Context(), chat, phoneCall(raw), p.Action{Name: call.Name, WindowID: "w", WindowRevision: 5, Origin: "https://phone.example"}); out.Outcome != toolresult.ToolNotDispatched {
			t.Fatal(raw, out)
		}
	}
	a, _, err := reg.ApprovalFor(t.Context(), chat, 1, call)
	if err != nil {
		t.Fatal(err)
	}
	manager.window.ID = "replacement"
	if out := reg.ExecuteAuthorized(t.Context(), chat, call, a); out.Outcome == toolresult.ToolCompleted || len(manager.actions) != 0 {
		t.Fatal("approval transferred to another window", out)
	}
}

func TestDeviceToolErrorsHidePage(t *testing.T) {
	manager, chat := phoneFixture()
	reg := New(nil, nil, nil, nil, manager, nil)
	for _, tc := range []struct {
		status                    b.Status
		availability, lease, want string
	}{
		{b.Ready, "online", "awaiting_user", "✓「交给助理」"},
		{b.Ready, "online", "expired", "已失效"},
		{b.Ready, "offline", "expired", "切回前台"},
		{b.Closed, "offline", "", "已结束"},
		{b.Interrupted, "offline", "", "已结束"},
	} {
		manager.window.Status, manager.window.Availability, manager.window.DeviceLease = tc.status, tc.availability, tc.lease
		for _, raw := range []string{`{"action":"observe"}`, `{"action":"observe","task_id":"w"}`} {
			if _, _, err := reg.ApprovalFor(t.Context(), chat, 1, phoneCall(raw)); err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "private") || strings.Contains(err.Error(), "phone.example") {
				t.Fatalf("%+v: %v", tc, err)
			}
		}
		list := reg.ExecuteAuthorized(t.Context(), chat, tool.Call{ToolCall: llm.ToolCall{Name: "browser.manage_windows", Arguments: `{"action":"list"}`}}, p.Action{})
		if strings.Contains(list.Content, "private") || strings.Contains(list.Content, "phone.example") || tc.status == b.Ready && (!strings.Contains(list.Content, tc.lease) || !strings.Contains(list.Content, tc.availability)) {
			t.Fatal(list)
		}
	}
	manager.window.Status, manager.window.DeviceLease, manager.window.Availability = b.Ready, "active", "online"
	for _, raw := range []string{`{"action":"observe","task_id":"foreign"}`, `{"action":"navigate","url":"https://other.example"}`} {
		if _, _, err := reg.ApprovalFor(t.Context(), chat, 1, phoneCall(raw)); err == nil {
			t.Fatal(raw)
		}
	}
	chat.SessionID = "other"
	if _, _, err := reg.ApprovalFor(t.Context(), chat, 1, phoneCall(`{"action":"observe","task_id":"w"}`)); err == nil {
		t.Fatal("cross-session window")
	}
}

func TestDeviceToolUsesExistingWebsiteAndInputApproval(t *testing.T) {
	manager, chat := phoneFixture()
	reg := New(nil, nil, nil, nil, manager, nil)
	for _, tc := range []struct {
		args, kind string
		input      bool
	}{
		{`{"action":"navigate","url":"https://phone.example/next"}`, "navigate", false},
		{`{"action":"click","ref":"e1"}`, "click", true},
		{`{"action":"type","ref":"e1","text":"你好"}`, "type", true},
	} {
		call := phoneCall(tc.args)
		a, needed, err := reg.ApprovalFor(t.Context(), chat, 1, call)
		if err != nil || !needed || a.Sensitive != tc.input || a.ScreenOnly != tc.input || a.Navigation == tc.input || !reg.HasEffect(call) {
			t.Fatal(a, err)
		}
		a.Category = p.Websites
		if got := p.Decisions(a.Category, p.ApprovalAction(a)); tc.input && !slices.Equal(got, []string{p.AllowOnce, p.Deny}) || !tc.input && !slices.Equal(got, p.Decisions(p.Websites, "browser.manage_windows#navigation")) {
			t.Fatal(tc.kind, got)
		}
		if out := reg.ExecuteAuthorized(t.Context(), chat, call, a); out.Outcome != toolresult.ToolCompleted {
			t.Fatal(out)
		}
		got := manager.actions[len(manager.actions)-1]
		if got.Kind != tc.kind || got.OrdinaryOnly || tc.input && got.Ref != "e1" || tc.kind == "type" && got.Text != "你好" || tc.kind == "navigate" && got.URL != "https://phone.example/next" {
			t.Fatal(got)
		}
	}
}
