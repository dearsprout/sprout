package job

import (
	"errors"
	"time"

	"github.com/dearsprout/sprout/internal/shared/record"
)

var (
	ErrNoWork = errors.New("no work available")
	ErrLease  = record.ErrLeaseLost
)

// Work holds durable execution state. R is the owner's read-only resume view.
type Work[R any] struct {
	State             string    `json:"state"`
	Owner             string    `json:"-"`
	Generation        int64     `json:"-"`
	Failures          int       `json:"-"`
	Resume            *R        `json:"-"`
	Result            string    `json:"result,omitempty"`
	Error             string    `json:"error,omitempty"`
	UpdatedAt         time.Time `json:"updatedAt"`
	WaitingApprovalID string    `json:"waitingApprovalId,omitempty"`
}
