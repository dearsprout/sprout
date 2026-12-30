package coordinator

import (
	"context"
	delegationdata "github.com/dearsprout/sprout/internal/features/delegation/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
)

type Reader interface {
	WorkByID(context.Context, string, string) (workdata.Work, error)
}

type Lister interface {
	DelegationTasks(context.Context, delegationdata.TaskQuery) ([]delegationdata.TaskRecord, error)
}

type Submitter interface {
	SubmitDelegatedWork(context.Context, workdata.Work, workdata.Submission, delegationdata.Prepare) (workdata.Work, error)
}

type InputStore interface {
	SendDelegatedInput(context.Context, workdata.Work, string, string, string, delegationdata.InputPolicy) (workdata.Work, error)
	RecoverDelegatedInput(context.Context, workdata.Work, string, string, string, delegationdata.Ownership) (workdata.Work, bool, error)
}

type Canceller interface {
	CancelDelegatedWork(context.Context, workdata.Work, string, delegationdata.Ownership) error
}

type JoinStore interface {
	ParkDelegation(context.Context, workdata.Work, runagent.Checkpoint, delegationdata.WaitPolicy) (bool, error)
	DelegatedChildren(context.Context, workdata.Work) ([]workdata.Work, error)
}

// Policy belongs to the product. Its methods are pure; in particular prompt
// checkpoint decoding and role/depth restrictions never belong to this package.
type Policy interface {
	Prepare(workdata.Work, workdata.Submission, *workdata.Work) (workdata.Submission, error)
	Owns(workdata.Work, workdata.Work) bool
	DirectChildren(workdata.Work) bool
	SendAllowed(workdata.Work, workdata.Work) error
	InputAllowed(workdata.Work, workdata.Work) error
	Input(workdata.Work, workdata.Work) ([]string, error)
	Wait(workdata.Work, runagent.Checkpoint) (int64, error)
	Child(workdata.Work) bool
}
