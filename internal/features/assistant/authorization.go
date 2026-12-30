package assistant

import (
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"

	"context"

	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
	permissions "github.com/dearsprout/sprout/internal/security/review/permission"
)

// Authorizer is the execution-only port. It deliberately cannot modify user
// rules or submit an approval decision. Pending creation and one-shot consumption
// stay in a single durable transaction with the work checkpoint.
type Authorizer interface {
	PrepareDispatch(context.Context, workdata.Work, permissions.Action, runagent.Checkpoint) (permissions.Authorization, error)
}
