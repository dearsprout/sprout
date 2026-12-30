package contract

import (
	"github.com/dearsprout/sprout/internal/runtime/job"
	"time"
)

type ScheduleFacts struct {
	Session                                      string
	Busy, Unread, Unreviewed                     bool
	Checked, LastMessage, FollowUp, OldestReview time.Time
	BackoffSeconds                               int
}

type SchedulePolicy struct {
	Decide func(ScheduleFacts, time.Time) job.Decision
	Delay  func(int, bool) int
	Batch  int
}
