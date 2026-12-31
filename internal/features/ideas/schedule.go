package ideas

import (
	"context"
	data "github.com/dearsprout/sprout/internal/features/ideas/contract"
	"github.com/dearsprout/sprout/internal/runtime/job"
	"time"
)

func DailyDecision(f data.ScheduleFacts, local time.Time) job.Decision {
	if !f.Pending && !f.Changed && f.LastDay == "" {
		return job.Decision{Reason: "unchanged"}
	}
	next := time.Date(local.Year(), local.Month(), local.Day(), 7, 0, 0, 0, local.Location())
	if local.Hour() >= 22 {
		next = next.AddDate(0, 0, 1)
	}
	if day, err := time.ParseInLocation(time.DateOnly, f.LastDay, local.Location()); err == nil && next.Format(time.DateOnly) <= f.LastDay {
		next = time.Date(day.Year(), day.Month(), day.Day()+1, 7, 0, 0, 0, local.Location())
	}
	if local.Before(next) {
		return job.Decision{Reason: "next_window", Next: next}
	}
	return job.Decision{Admit: true, Reason: "pending_ideas"}
}

func Check(models func() []string, admit func(context.Context, []string, time.Time) error) job.Check {
	return job.Check{Name: data.WorkKind, Interval: time.Minute, Timeout: 3 * time.Second, Run: func(ctx context.Context, now time.Time) error { return admit(ctx, models(), now) }}
}
