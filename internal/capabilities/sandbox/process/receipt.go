package process

import (
	execcontract "github.com/dearsprout/sprout/internal/capabilities/sandbox/exec"
)

// Result never appears in user messages or a client-facing activity event.
// Sequence belongs to this database instance, not the external process host.
type Result struct {
	Sequence int64
	CallID   string
	Round    int
	Result   execcontract.Result
}
