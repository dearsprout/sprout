package dispatch

import (
	"testing"

	roles "github.com/dearsprout/sprout/internal/features/roles/contract"
	tooldata "github.com/dearsprout/sprout/internal/features/tool/contract"
	work "github.com/dearsprout/sprout/internal/features/work/contract"
)

func TestMailboxToolScope(t *testing.T) {
	w := work.Work{Submission: work.Submission{Kind: "mailbox", Scheduled: true, BackgroundSilent: true}}
	if subject := w.ApprovalSubject(); !subject.Unattended || subject.Exec || subject.Websites || subject.Connectors {
		t.Fatal("unexpected foreground rights", subject)
	}
	var e roles.Entry
	e.Scope = tooldata.Shared
	for _, name := range []string{"process.exec", "sprout.set_config", "permission.preapprove", "browser.click", "file.write", "subagent.run"} {
		e.Spec.Name = name
		if Available(e, w) {
			t.Fatal(name)
		}
	}
	// Names alone cannot grant access. Test both kinds of declared reads.
	e.Spec.Name = "connector.invoke"
	if Available(e, w) {
		t.Fatal("name granted a bound read")
	}
	e.Spec.Name = "fixture.lookup"
	e.ConnectorLookup = true
	if !Available(e, w) {
		t.Fatal("lookup unavailable")
	}
	e.ConnectorLookup = false
	e.Binding = tooldata.ConnectorBinding
	if !Available(e, w) {
		t.Fatal("invocation unavailable")
	}
	e.Binding = 0
	e.Scope, e.Spec.Name = tooldata.AppResearch, "browser.search"
	if !Available(e, w) {
		t.Fatal("public lookup unavailable")
	}
	w.BackgroundSilent = false
	if Available(e, w) {
		t.Fatal("invalid submission received tools")
	}
}
