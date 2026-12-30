package assistant

import (
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"

	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/security/approval"
)

func testAuthorizer(store any) Authorizer {
	if a, ok := store.(Authorizer); ok {
		return a
	}
	if s, ok := store.(approval.DispatchStore[workdata.Work, runagent.Checkpoint]); ok {
		return approval.NewDispatcher(s)
	}
	return nil // fixtures without browser/connector execution have no authorization capability
}
