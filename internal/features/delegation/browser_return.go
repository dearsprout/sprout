package delegation

import (
	browser "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
	browserreportdata "github.com/dearsprout/sprout/internal/features/browser/report/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
)

// BrowserReturn prepares another planner turn for a user-returned window.
// The old report remains immutable; returning control grants no site permission
// and does not certify that the user solved the challenge.
func BrowserReturn(parent, previous workdata.Work, window browser.Run, id string) (workdata.Submission, bool) {
	if !BrowserOwner(parent, previous) || previous.DelegationRecipientID != parent.ID ||
		parent.State == "cancelled" || parent.State == "failed" ||
		(previous.State != "failed" && previous.State != "completed") ||
		window.Runtime != "cloud" || window.SessionID != previous.SessionID || window.WorkID != previous.ID ||
		window.Status != browser.Ready || window.Controller != browser.Assistant {
		return workdata.Submission{}, false
	}
	report, err := browserreportdata.Parse(previous.Result)
	if err != nil || report.Status != browserreportdata.NeedsInput {
		return workdata.Submission{}, false
	}
	input := previous.Submission
	input.ID, input.ParentID = id, previous.ID
	input.BrowserWindowID = window.ID
	// Do not replay the original navigation destination or stale tab selection.
	input.BrowserContext = `{"control_returned":true}`
	return input, true
}
