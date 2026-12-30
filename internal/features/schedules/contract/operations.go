package contract

import (
	"time"
)

// Operations defines the domain callbacks needed by persistence.
type Operations struct {
	Kind          func(t Task) string
	Normalize     func(task *Task, now time.Time) error
	RecoveryDelay func(attempt int) time.Duration
}
