package delegation

import (
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"

	browser "github.com/dearsprout/sprout/internal/capabilities/browser/contract"

	"github.com/dearsprout/sprout/internal/runtime/job"
	"testing"
)

func TestBrowserReturnScopeAndTerminalPolicy(t *testing.T) {
	parent := workdata.Work{Submission: workdata.Submission{ID: "parent", SessionID: "session", Kind: "chat"}, Work: job.Work[workdata.Resume]{State: "completed"}}
	previous := workdata.Work{Submission: workdata.Submission{ID: "previous", ParentID: "parent", SessionID: "session", Kind: "subagent", Text: "Original scope", Model: "fixture", DelegationRole: workdata.DelegationBrowser, DelegationRecipientID: "parent", DelegationDepth: 1, BrowserBinding: workdata.BrowserBinding{BrowserContext: `{"url":"https://old.example"}`}}, Work: job.Work[workdata.Resume]{State: "failed", Result: `{"status":"needs_input","reason":"captcha","summary":"Verify"}`}}
	window := browser.Run{ID: "window", SessionID: "session", WorkID: "previous", Runtime: "cloud", Status: browser.Ready, Controller: browser.Assistant}
	input, ok := BrowserReturn(parent, previous, window, "next")
	if !ok || input.ParentID != previous.ID || input.Text != previous.Text || input.Model != previous.Model || input.BrowserWindowID != window.ID || input.BrowserContext == previous.BrowserContext {
		t.Fatalf("continuation scope: %+v", input)
	}
	for _, name := range []string{"cancelled_parent", "failed_parent", "cancelled_child", "running_child", "different_recipient", "cross_session", "user_owned", "closed", "blocked", "completed", "background"} {
		t.Run(name, func(t *testing.T) {
			p, old, run := parent, previous, window
			switch name {
			case "cancelled_parent":
				p.State = "cancelled"
			case "failed_parent":
				p.State = "failed"
			case "cancelled_child":
				old.State = "cancelled"
			case "running_child":
				old.State = "running"
			case "different_recipient":
				old.DelegationRecipientID = "other"
			case "cross_session":
				run.SessionID = "other"
			case "user_owned":
				run.Controller = browser.User
			case "closed":
				run.Status = browser.Closed
			case "blocked":
				old.Result = `{"status":"blocked","reason":"browser_error","summary":"failed"}`
			case "completed":
				old.Result = `{"status":"completed","summary":"done"}`
			case "background":
				old.BackgroundSilent = true
			}
			if _, ok := BrowserReturn(p, old, run, "next"); ok {
				t.Fatal("unexpected continuation")
			}
		})
	}
}
