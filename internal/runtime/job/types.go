package job

import "time"

type Lease struct {
	JobID, Owner string
	Generation   int64
	ExpiresAt    time.Time
}
type State string
type Job struct {
	ID, Kind, Ref, LaneKey string
	State                  State
	AvailableAt            time.Time
}
type Claim struct {
	Job   Job
	Lease Lease
}
type WaitRef struct {
	Kind, Ref string
	Deadline  time.Time
}
