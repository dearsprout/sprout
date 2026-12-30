package goals

import (
	"context"
	"time"

	data "github.com/dearsprout/sprout/internal/features/goals/contract"
	"github.com/dearsprout/sprout/internal/runtime/job"
)

func Schedule() data.SchedulePolicy {
	return data.SchedulePolicy{Decide: BookkeepingDecision, Batch: 4, Delay: func(seconds int, failed bool) int {
		if !failed {
			return 0
		}
		b := job.Backoff{Initial: time.Minute, Limit: time.Hour}
		return int(b.Advance(time.Duration(seconds)*time.Second) / time.Second)
	}}
}

func BookkeepingDecision(f data.ScheduleFacts, now time.Time) job.Decision {
	if f.Busy {
		return job.Decision{Reason: "busy"}
	}
	next := f.Checked.Add(max(time.Minute, time.Duration(f.BackoffSeconds)*time.Second))
	if idle := f.LastMessage.Add(data.IdlePeriod); idle.After(next) {
		next = idle
	}
	if now.Before(next) {
		return job.Decision{Reason: "waiting", Next: next}
	}
	switch {
	case f.Unread:
		return job.Decision{Admit: true, Reason: "new_message"}
	case f.Unreviewed:
		return job.Decision{Admit: true, Reason: "unreviewed"}
	}
	next = f.FollowUp
	if pulse := f.OldestReview.Add(data.PulsePeriod); !f.OldestReview.IsZero() && (next.IsZero() || pulse.Before(next)) {
		next = pulse
	}
	if next.IsZero() || now.Before(next) {
		return job.Decision{Reason: "no_change", Next: next}
	}
	return job.Decision{Admit: true, Reason: "due"}
}

func Check(models func() []string, admit func(context.Context, []string, time.Time) error) job.Check {
	return job.Check{Name: data.BookkeepingKind, Interval: time.Minute, Timeout: 3 * time.Second, Run: func(ctx context.Context, now time.Time) error {
		return admit(ctx, models(), now)
	}}
}
