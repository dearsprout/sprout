package contract

import (
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
)

// These pure callbacks run against fresh records in a short fenced transaction.
// They must not perform I/O. This keeps policy outside SQL without introducing
// a check/use race between authorization and committing a child or private input.
type Prepare func(parent workdata.Work, previous *workdata.Work) (workdata.Submission, error)

// Authorize also runs for a replay. Prepare only runs for a new input, so
// replaying a committed receipt does not depend on decoding a newer checkpoint.
type InputPolicy struct {
	Resume    Prepare
	Authorize Ownership
	Prepare   func(parent, child workdata.Work) ([]string, error)
}

type Ownership func(parent, child workdata.Work) error

type WaitPolicy func(parent workdata.Work, checkpoint runagent.Checkpoint) (int64, error)
