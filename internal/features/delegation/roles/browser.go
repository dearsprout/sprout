package roles

import (
	"context"
	"encoding/json"
	"strings"

	browserdata "github.com/dearsprout/sprout/internal/features/browser/contract"
	browserreportdata "github.com/dearsprout/sprout/internal/features/browser/report/contract"
	promptdata "github.com/dearsprout/sprout/internal/features/prompts/contract"
	assistantdata "github.com/dearsprout/sprout/internal/features/roles/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/hook"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	rendered "github.com/dearsprout/sprout/internal/runtime/prompt"
	permissions "github.com/dearsprout/sprout/internal/security/review/permission"
	"github.com/dearsprout/sprout/internal/shared/toolresult"
)

func Browser(ctx context.Context, r *assistantdata.Role) error {
	if err := assignment(ctx, r); err != nil {
		return err
	}
	w := r.Work
	r.Mailboxes()
	if store, ok := r.Store.(interface {
		ParkBrowserWork(context.Context, workdata.Work) (bool, error)
	}); ok {
		r.Agent.Hooks = append(r.Agent.Hooks, hook.Hook{Event: hook.BeforeStep, Handler: func(ctx context.Context, e hook.Payload) (hook.Decision, error) {
			parked, err := store.ParkBrowserWork(ctx, w)
			if err != nil {
				return hook.Decision{}, &runagent.PersistenceError{Cause: err}
			}
			if parked {
				return hook.Decision{Verdict: hook.Wait, Reason: "control", Ref: w.ID}, nil
			}
			return hook.Decision{}, nil
		}})
	}
	if r.Agent.ID == "conversation" {
		r.Agent.Budget.MaxSteps = 16
	}
	r.Agent.Output = &runagent.OutputSpec{TerminalTool: browserreportdata.BrowserReport, Final: &runagent.FinalPolicy{
		Prompts: []rendered.Block{{Body: promptdata.Resolve(ctx, "browser/report-required") + "\n\n" + browserdata.BrowserModeInstructions(ctx, w)}},
		Tools:   []string{browserreportdata.BrowserReport}, Choice: llm.ToolChoice{Mode: "tool", Name: browserreportdata.BrowserReport}, Attempts: 2,
		Project: func(ctx context.Context, s runagent.Snapshot) ([]runagent.Item, error) {
			return BrowserReportHistory(s), nil
		},
	}, Validate: validateReport}
	r.OnStop(func(ctx context.Context, e hook.Payload) (hook.Decision, error) {
		report, err := browserreportdata.Parse(e.Text)
		if err != nil {
			return hook.Decision{}, err
		}
		failure := ""
		if report.Status != browserreportdata.Completed {
			failure = "browser_report_" + report.Status
			if report.Reason != "" {
				failure += ": " + report.Reason
			}
		}
		return hook.Decision{}, r.Store.Finish(ctx, w, e.Text, failure)
	})
	r.OnFailure(func(ctx context.Context, e hook.Payload) (hook.Decision, error) {
		report := MissingBrowserReport(ctx, r.Resume(ctx))
		raw, _ := json.Marshal(report)
		return hook.Decision{}, r.Store.Finish(ctx, w, string(raw), e.Failure.Error())
	})
	return r.DeclareTools(ctx, false)
}
func validateReport(ctx context.Context, it runagent.Item) (runagent.Validation, error) {
	return ValidateReport(runagent.Current(ctx), it)
}
func ValidateReport(s runagent.Snapshot, it runagent.Item) (runagent.Validation, error) {
	retry := runagent.Validation{Finalize: true}
	if len(it.Calls()) != 1 || it.Calls()[0].Name != browserreportdata.BrowserReport {
		return retry, nil
	}
	report, _, err := browserreportdata.ParseModelInput(it.Calls()[0].Arguments)
	if err != nil {
		return retry, nil
	}
	if report.Status == browserreportdata.Completed {
		_, unknown := runagent.Effects(s.Items)
		if !browserObserved(s) || len(unknown) > 0 {
			return retry, nil
		}
	}
	report.ApprovalFacts = browserApprovals(s.Items)
	report.Summary = approvalText(report.Summary, report.ApprovalFacts, browserreportdata.MaxSummaryBytes)
	raw, err := json.Marshal(report)
	return runagent.Validation{Structured: raw}, err
}
func browserObserved(cp runagent.Snapshot) bool {
	type callKey struct {
		id    string
		round int
	}
	calls := map[callKey]string{}
	for _, m := range cp.Items {
		for _, c := range m.Calls() {
			calls[callKey{c.ID, c.Step}] = c.Name
		}
		if m.Role != "tool" || m.ToolOutcome != toolresult.ToolCompleted {
			continue
		}
		if browserdata.IsPageTool(calls[callKey{m.CallID(), m.ToolRound}]) {
			var result struct {
				Page *struct{ URL string } `json:"page"`
			}
			if json.Unmarshal([]byte(m.Text()), &result) == nil && result.Page != nil && result.Page.URL != "" {
				return true
			}
		}
	}
	return false
}

func MissingBrowserReport(ctx context.Context, cp runagent.Snapshot) browserreportdata.Report {
	facts := browserApprovals(cp.Items)
	summary := promptdata.Resolve(ctx, "browser/report-missing")
	_, admitted := cp.Cursor.EffectInFlight()
	_, unknown := runagent.Effects(cp.Items)
	if len(unknown) > 0 || admitted {
		summary += "\n" + promptdata.Resolve(ctx, "browser/report-uncertain")
	}
	// Keep the host status separate from verbatim, untrusted page evidence.
	if len(facts) != 0 {
		summary += "\n" + approvalSentence(facts)
	}
	summary += "\n" + string(browserEvidence(cp, 5500))
	// Keep internal failure details out of the report's presentation summary.
	return browserreportdata.Report{ApprovalFacts: facts, Status: browserreportdata.Blocked, Reason: "browser_error", Summary: strings.TrimSpace(summary)}
}

func browserEvidence(cp runagent.Snapshot, limit int) []byte {
	type key struct {
		id    string
		round int
	}
	calls := map[key]string{}
	for _, m := range cp.Items {
		for _, c := range m.Calls() {
			calls[key{c.ID, c.Step}] = c.Name
		}
	}
	type item struct {
		Round   int    `json:"round"`
		Tool    string `json:"tool"`
		Outcome string `json:"outcome"`
		URL     string `json:"url,omitempty"`
		Title   string `json:"title,omitempty"`
		Text    string `json:"text,omitempty"`
		Error   string `json:"error,omitempty"`
	}
	items := []item{}
	seen := map[string]bool{}
	for i := len(cp.Items) - 1; i >= 0 && len(items) < 10; i-- {
		m := cp.Items[i]
		if m.Role != "tool" {
			continue
		}
		name := calls[key{m.CallID(), m.ToolRound}]
		if !strings.HasPrefix(name, "browser.") {
			continue
		}
		var v struct {
			Page  *struct{ URL, Title, Text string }
			Error string
		}
		if json.Unmarshal([]byte(m.Text()), &v) != nil {
			continue
		}
		e := item{Round: m.ToolRound, Tool: name, Outcome: string(m.ToolOutcome)}
		if v.Error != "" {
			e.Error = assistantdata.Trim(v.Error, 400)
		} else if m.ToolOutcome == toolresult.ToolCompleted && v.Page != nil && v.Page.Text != "" {
			if seen[v.Page.URL] {
				continue
			}
			seen[v.Page.URL] = true
			e.URL = assistantdata.Trim(v.Page.URL, 700)
			e.Title = assistantdata.Trim(v.Page.Title, 200)
			e.Text = assistantdata.Trim(strings.ReplaceAll(v.Page.Text, "\x00", ""), min(6000, limit/3))
		} else {
			continue
		}
		candidate := append(items, e)
		raw, _ := json.Marshal(candidate)
		if len(raw) > limit {
			continue
		}
		items = candidate
	}
	raw, _ := json.Marshal(items)
	return raw
}

func BrowserReportHistory(cp runagent.Snapshot) []runagent.Item {
	history := []runagent.Item{}
	// Include the current task and explicitly supplied updates, not old assistant
	// plans, tool schemas or calls that invite another browsing action.
	for _, m := range cp.Items {
		if m.Role == "user" {
			m.SetText(assistantdata.Trim(m.Text(), 4000))
			history = append(history, m)
		}
	}
	if len(history) > 4 {
		history = append(history[:1], history[len(history)-3:]...)
	}
	_, uncertain := runagent.Effects(cp.Items)
	data := struct {
		ApprovalFacts              []permissions.ApprovalFact `json:"approvalFacts"`
		ExplorationRoundsExhausted bool                       `json:"explorationRoundsExhausted"`
		Evidence                   json.RawMessage            `json:"observations"`
		Uncertain                  []string                   `json:"uncertainActions,omitempty"`
		Attempt                    int                        `json:"reportAttempt"`
		PreviousText               string                     `json:"previousText,omitempty"`
		PreviousCalls              []reportRepairCall         `json:"previousCalls,omitempty"`
	}{ApprovalFacts: browserApprovals(cp.Items), ExplorationRoundsExhausted: cp.Cursor.Steps-max(0, cp.Cursor.FinalAttempts-1) >= max(16, cp.Cursor.StepFloor),
		Evidence: browserEvidence(cp, 24<<10), Uncertain: uncertain, Attempt: cp.Cursor.FinalAttempts}
	if cp.Cursor.FinalAttempts > 1 {
		for i := len(cp.Items) - 1; i >= 0; i-- {
			if cp.Items[i].Role == "assistant" {
				data.PreviousText = assistantdata.Trim(cp.Items[i].Text(), 2000)
				for _, call := range cp.Items[i].Calls() {
					data.PreviousCalls = append(data.PreviousCalls, reportRepairCall{Name: call.Name, Arguments: assistantdata.Trim(call.Arguments, 128<<10)})
				}
				break
			}
		}
	}
	raw, _ := json.Marshal(data)
	return append(history, runagent.Text("system", string(raw)).WithQuoted(true))
}

// Arguments remain strings so an invalid JSON candidate survives correction.
type reportRepairCall struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}
