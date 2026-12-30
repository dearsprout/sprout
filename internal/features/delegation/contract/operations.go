package contract

import (
	browser "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
)

// Operations defines the domain callbacks needed by persistence.
type Operations struct {
	PrepareChild  func(workdata.Work, workdata.Submission, *workdata.Work) (workdata.Submission, error)
	BrowserOwner  func(parent, child workdata.Work) bool
	BrowserReturn func(parent, previous workdata.Work, window browser.Run, id string) (workdata.Submission, bool)
}
