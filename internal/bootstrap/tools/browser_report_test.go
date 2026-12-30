package tools

import (
	"encoding/json"
	"testing"

	browserreportdata "github.com/dearsprout/sprout/internal/features/browser/report/contract"
	browsertools "github.com/dearsprout/sprout/internal/features/browser/tools"
	assistantdata "github.com/dearsprout/sprout/internal/features/roles/contract"
	tooldata "github.com/dearsprout/sprout/internal/features/tool/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
)

func TestBrowserReportHandlerRejectsOtherRoles(t *testing.T) {
	call := rttool.Call{ToolCall: llm.ToolCall{Arguments: `{"status":"completed","summary":"已核对实际页面"}`, Name: browserreportdata.BrowserReport}}
	for _, submission := range []workdata.Submission{
		{Kind: "chat"},
		{Kind: "subagent"},
		{Kind: "subagent", DelegationRole: workdata.DelegationPublicResearch},
		{Kind: "subagent", DelegationRole: workdata.DelegationBrowser, DelegationContinuation: true},
		{Kind: "subagent", DelegationRole: workdata.DelegationBrowser, Scheduled: true},
	} {
		if _, err := browsertools.BrowserReport(t.Context(), assistantdata.Invocation{Work: workdata.Work{Submission: submission}, Call: call}, nil); err == nil {
			t.Fatalf("report accepted from %+v", submission)
		}
	}
	work := assistantdata.Invocation{Work: workdata.Work{Submission: workdata.Submission{Kind: "subagent", DelegationRole: workdata.DelegationBrowser}}, Call: call}
	got, err := browsertools.BrowserReport(t.Context(), work, nil)
	if err != nil {
		t.Fatal(err)
	}
	if report, ok := got.(browserreportdata.Report); !ok || report.Status != browserreportdata.Completed || report.Summary != "已核对实际页面" {
		t.Fatalf("report=%+v", got)
	}
	work.Call.Arguments = `{"status":"completed","summary":"x","summary":"y"}`
	if _, err := browsertools.BrowserReport(t.Context(), work, nil); err == nil {
		t.Fatal("raw duplicate fields were lost before report validation")
	}
}

func TestBrowserReportRegistrationIsNonEffectful(t *testing.T) {
	r := New(nil, nil, nil, nil, nil, nil)
	r.browserTools().RegisterBrowserReport()
	e := r.Entries.Get(browserreportdata.BrowserReport)
	if e.Mode == tooldata.Change || e.Scope != tooldata.Report || e.PromptID != "tools/browser-report" {
		t.Fatalf("incorrect report registration: %+v", e)
	}
	var schema map[string]any
	if err := json.Unmarshal(e.Spec.Parameters, &schema); err != nil {
		t.Fatal(err)
	}
	properties := schema["properties"].(map[string]any)
	if len(properties) != 5 || properties["products"] == nil || properties["artifacts"] == nil {
		t.Fatalf("evidence fields missing: %+v", properties)
	}
	status := properties["status"].(map[string]any)["enum"].([]any)
	if len(status) != 3 || status[0] != browserreportdata.Completed || status[1] != browserreportdata.NeedsInput || status[2] != browserreportdata.Blocked {
		t.Fatalf("wrong statuses: %+v", status)
	}
}

func TestReportEnvelopeRepairIsScopedToReportTool(t *testing.T) {
	r := New(nil, nil, nil, nil, nil, nil)
	r.browserTools().RegisterBrowserReport()
	e := r.Entries.Get(browserreportdata.BrowserReport)
	call := rttool.Call{ToolCall: llm.ToolCall{Arguments: `{"status":"blocked","summary":"只读到标题，未核实原文。"}}`, Name: browserreportdata.BrowserReport}}
	args, err := browsertools.ValidateReport(e.Fields, call)
	if err != nil {
		t.Fatal(err)
	}
	w := assistantdata.Invocation{Work: workdata.Work{Submission: workdata.Submission{Kind: "subagent", DelegationRole: workdata.DelegationBrowser}}, Call: call}
	got, err := browsertools.BrowserReport(t.Context(), w, args)
	if err != nil || got.(browserreportdata.Report).Status != browserreportdata.Blocked {
		t.Fatalf("report=%+v err=%v", got, err)
	}
	if w.Call.Arguments != call.Arguments {
		t.Fatal("original arguments mutated")
	}
	call.Name = "browser.act"
	if _, err := browsertools.ValidateReport(e.Fields, call); err == nil {
		t.Fatal("repair leaked into browser actions")
	}
}
