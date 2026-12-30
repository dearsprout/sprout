package tools

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	browser "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
	browserdata "github.com/dearsprout/sprout/internal/features/browser/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
	permissions "github.com/dearsprout/sprout/internal/security/review/permission"
	"github.com/dearsprout/sprout/internal/shared/dom"
	"github.com/dearsprout/sprout/internal/shared/toolresult"
)

type groupedBrowser struct {
	browserdata.Browser
	actions       []browser.Action
	ordinaryKind  string
	inspectedStep *browser.Step
}

func (*groupedBrowser) Available() bool { return true }

func (*groupedBrowser) Get(context.Context, string, string) (browser.Snapshot, error) {
	return browser.Snapshot{Run: browser.Run{ID: "w", WorkID: "child", Runtime: "cloud", Status: browser.Ready, Controller: browser.Assistant, URL: "https://example.com", Revision: 4}, Tabs: []browser.Tab{{ID: "t1", URL: "https://example.com", Active: true}}}, nil
}

func (b *groupedBrowser) List(ctx context.Context, session string) (browser.List, error) {
	run, _ := b.Get(ctx, session, "w")
	return browser.List{Runs: []browser.Snapshot{run}}, nil
}

func (b *groupedBrowser) InspectAction(_ context.Context, _, _ string, a browser.Action) (dom.PreparedTarget, error) {
	b.ordinaryKind = a.Kind
	b.inspectedStep = a.Step
	return dom.PreparedTarget{Ref: a.Ref, Signature: "bound", Evidence: dom.ActionEvidence{Operation: a.Kind, Classification: "sensitive"}}, nil
}

func (b *groupedBrowser) Act(_ context.Context, _, _ string, _ browser.Controller, a browser.Action) (browser.Result, error) {
	b.actions = append(b.actions, a)
	run, _ := b.Get(context.Background(), "s", "w")
	return browser.Result{Run: run}, nil
}

func TestGroupedBrowserPreservesOperationApprovalAndDispatch(t *testing.T) {
	b := &groupedBrowser{}
	r := New(nil, nil, nil, nil, b, nil)
	w := workdata.Work{Submission: workdata.Submission{ID: "child", Kind: "subagent", SessionID: "s", DelegationRole: workdata.DelegationBrowser}}
	for _, tc := range []struct {
		Kind, args string
		navigation bool
	}{
		{"navigate", `{"url":"https://example.com/next"}`, true},
		{"click", `{"ref":"e1"}`, false},
		{"fill", `{"ref":"e1","text":"hello"}`, false},
	} {
		var args map[string]any
		_ = json.Unmarshal([]byte(tc.args), &args)
		args["kind"] = tc.Kind
		raw, _ := json.Marshal(map[string]any{"tab": "t1", "intent": "Test", "actions": []any{args}})
		call := rttool.Call{ToolCall: llm.ToolCall{Arguments: string(raw), ID: tc.Kind, Name: "browser.act"}}
		action, needed, err := r.ApprovalFor(t.Context(), w, 1, call)
		if err != nil || !needed || action.Name != call.Name || action.Navigation != tc.navigation || action.Sensitive == tc.navigation {
			t.Fatalf("approval: %+v %v", action, err)
		}
		action.Category = permissions.Websites
		decisions := permissions.Decisions(action.Category, permissions.ApprovalAction(action))
		if (len(decisions) > 2) != tc.navigation {
			t.Fatal("sensitive operation acquired persistent consent", decisions)
		}
		if got := r.ExecuteAuthorized(t.Context(), w, call, action); got.Outcome != toolresult.ToolCompleted {
			t.Fatal(got)
		}
		want := tc.Kind
		if want == "fill" {
			want = "type"
		}
		last := b.actions[len(b.actions)-1]
		if last.Kind != "step" || last.Step.Kind != tc.Kind || last.ExpectedRevision != 4 || (want != "navigate" && b.ordinaryKind != want) {
			t.Fatal(last, b.ordinaryKind)
		}
	}
	before := len(b.actions)
	for _, raw := range []string{`{"tab":"t1","intent":"x","actions":[{"kind":"type","ref":"e1","text":"old spelling"}]}`, `{"tab":"t1","intent":"x","actions":[{"kind":"program","source":"x"}]}`, `{"tab":"t1","intent":"x","actions":[{"kind":"click","ref":"e1","unexpected":true}]}`} {
		result := r.ExecuteAuthorized(t.Context(), w, rttool.Call{ToolCall: llm.ToolCall{Arguments: raw, Name: "browser.act"}}, permissions.Action{Name: "browser.act", Origin: "https://example.com", WindowID: "w"})
		if result.Outcome != toolresult.ToolNotDispatched {
			t.Fatal(result)
		}
	}
	if before != len(b.actions) {
		t.Fatal("invalid action dispatched")
	}
}

func TestCanonicalRegistryRejectsOldNames(t *testing.T) {
	r := New(nil, nil, publicSearchRetriever{}, nil, &groupedBrowser{}, nil)
	w := workdata.Work{Submission: workdata.Submission{Kind: "chat"}}
	for _, name := range []string{"web_search", "web_fetch", "browser_open", "browser_list", "browser_click", "browser_type", "browser_navigate", "browser.request_takeover", "subagent_spawn", "cron_create", "feed_status", "artifact_create", "process_write", "tool_load"} {
		if _, ok := r.Entries.Lookup(name); ok {
			t.Fatal("alias registered", name)
		}
		if result := r.ExecuteAuthorized(t.Context(), w, rttool.Call{ToolCall: llm.ToolCall{Arguments: `{}`, Name: name}}, permissions.Action{}); result.Outcome != toolresult.ToolNotDispatched {
			t.Fatal(name, result)
		}
	}
	for _, spec := range r.Specs(t.Context(), w) {
		if strings.Contains(spec.Name, ".") {
			continue
		}
		t.Fatal("noncanonical flat tool", spec.Name)
	}
}

func TestGroupedBrowserEffectsFollowSelectedOperation(t *testing.T) {
	r := New(nil, nil, nil, nil, &groupedBrowser{}, nil)
	for _, tc := range []struct {
		Name, args string
		Effect     bool
	}{
		{"browser.manage_windows", `{"action":"list"}`, false},
		{"browser.manage_windows", `{"action":"open","url":"https://example.com"}`, true},
		{"browser.manage_windows", `{"action":"close","task_id":"w"}`, true},
		{"browser.manage_tabs", `{"kind":"list"}`, false},
		{"browser.manage_tabs", `{"kind":"open","url":"https://example.com"}`, true},
		{"browser.act", `{"tab":"t1","intent":"read","actions":[{"kind":"navigate","url":"https://example.com"}]}`, true},
		{"browser.act", `{"tab":"t1","intent":"invalid","actions":[]}`, false},
	} {
		if got := r.HasEffect(rttool.Call{ToolCall: llm.ToolCall{Arguments: tc.args, Name: tc.Name}}); got != tc.Effect {
			t.Fatal(tc, got)
		}
	}
}

func TestGroupedPressApprovalCarriesActualKey(t *testing.T) {
	b := &groupedBrowser{}
	r := New(nil, nil, nil, nil, b, nil)
	w := workdata.Work{Submission: workdata.Submission{ID: "child", Kind: "subagent", SessionID: "s", DelegationRole: workdata.DelegationBrowser}}
	call := rttool.Call{ToolCall: llm.ToolCall{Arguments: `{"tab":"t1","intent":"search","actions":[{"kind":"press","ref":"e1","key":"Enter","modifiers":["Control"]}]}`, ID: "press", Name: "browser.act"}}
	_, needed, err := r.ApprovalFor(t.Context(), w, 1, call)
	if err != nil || !needed || b.inspectedStep == nil || b.inspectedStep.Key != "Enter" || len(b.inspectedStep.Modifiers) != 1 {
		t.Fatal(b.inspectedStep, needed, err)
	}
}

func TestBrowserWindowRuntimeValidation(t *testing.T) {
	manager := &groupedBrowser{}
	reg := New(nil, nil, nil, nil, manager, nil)
	chat := workdata.Work{Submission: workdata.Submission{ID: "chat", SessionID: "s", Kind: "chat"}}
	phone := chat
	phone.InstallationID = "offline"
	child := workdata.Work{Submission: workdata.Submission{ID: "child", Kind: "subagent", SessionID: "s", DelegationRole: workdata.DelegationBrowser, DeviceBinding: workdata.DeviceBinding{InstallationID: "offline"}}}
	const open = `{"action":"open","runtime":"device","url":"https://reading.example/"}`
	var spec struct {
		Properties map[string]struct{ Enum []string }
	}
	if err := json.Unmarshal(reg.Entries.Get("browser.manage_windows").Spec.Parameters, &spec); err != nil || strings.Join(spec.Properties["runtime"].Enum, ",") != "cloud,device" {
		t.Fatal(spec, err)
	}
	for _, tc := range []struct {
		work       workdata.Work
		args, want string
	}{
		{chat, open, "手机身份"},
		{phone, open, "离线"},
		{child, open, "专员"},
		{phone, `{"action":"open","runtime":"local"}`, "runtime"},
		{phone, `{"action":"open","runtime":"device","url":"about:blank"}`, "http"},
		{phone, `{"action":"open","runtime":"device"}`, "http"},
		{phone, `{"action":"open","runtime":"device","url":"https://reading.example","profile":"default"}`, "profile"},
		{phone, `{"action":"open","runtime":"device","task_id":"w"}`, "task_id"},
		{phone, `{"action":"open","runtime":"cloud","task_id":"w"}`, "task_id"},
		{phone, `{"action":"close","runtime":"device","task_id":"w"}`, "runtime"},
		{phone, `{"action":"list","runtime":"cloud"}`, "runtime"},
	} {
		call := rttool.Call{ToolCall: llm.ToolCall{ID: "open", Name: "browser.manage_windows", Arguments: tc.args}, Step: 1}
		action, needed, err := reg.ApprovalFor(t.Context(), tc.work, 1, call)
		if needed && (err == nil || !strings.Contains(err.Error(), tc.want)) {
			t.Fatal(tc.args, action, err)
		}
		got := reg.ExecuteAuthorized(t.Context(), tc.work, call, permissions.Action{Name: call.Name, WindowID: "w", Origin: "https://reading.example"})
		if got.Outcome == toolresult.ToolCompleted || !strings.Contains(got.Content, tc.want) || len(manager.actions) != 0 {
			t.Fatal(tc.args, got)
		}
	}
}

func (*groupedBrowser) DeviceAvailable(string) bool { return false }

type unavailableBrowser struct {
	browserdata.Browser
	ready bool
}

func (b *unavailableBrowser) Available() bool { return b.ready }
func (b *unavailableBrowser) OpenApproved(context.Context, string, string, string, string, string, string) (browser.Result, error) {
	return browser.Result{}, errors.Join(&browser.StartupError{Reason: "浏览器启动失败。", Repair: "本机修复命令"}, errors.New("unrelated private details"))
}

func TestBrowserWindowStartupGuidance(t *testing.T) {
	b := &unavailableBrowser{}
	r := New(nil, nil, nil, nil, b, nil)
	work := workdata.Work{Submission: workdata.Submission{Kind: "chat", SessionID: "s", ID: "w"}}
	call := rttool.Call{ToolCall: llm.ToolCall{Name: "browser.manage_windows", ID: "open", Arguments: `{"action":"open","url":"https://example.com"}`}}
	_, _, err := r.ApprovalFor(t.Context(), work, 1, call)
	if !errors.Is(err, permissions.ErrTargetUnavailable) || !errors.Is(err, browser.ErrUnavailable) || !strings.Contains(browser.StartupMessage(err), `setup.install(item="browser")`) {
		t.Fatal(err)
	}
	b.ready = true
	for _, args := range []string{call.Arguments, `{"action":"open"}`} {
		call.Arguments = args
		action, _, err := r.ApprovalFor(t.Context(), work, 1, call)
		if err != nil {
			t.Fatal(err)
		}
		got := r.ExecuteAuthorized(t.Context(), work, call, action)
		if got.Outcome != toolresult.ToolFailed || got.Content != rttool.ErrorResult("浏览器启动失败。本机修复命令") {
			t.Fatal(got)
		}
	}
}
