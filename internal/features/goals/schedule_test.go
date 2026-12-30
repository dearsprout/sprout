package goals

import (
	"testing"
	"time"

	data "github.com/dearsprout/sprout/internal/features/goals/contract"
)

func TestBookkeepingIdleAndDueBoundaries(t *testing.T) {
	loc, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 3, 8, 3, 1, 0, 0, loc)
	for _, f := range []data.ScheduleFacts{
		{Unread: true, LastMessage: now.Add(-2 * time.Minute)},
		{Unreviewed: true, Checked: now.Add(-time.Minute)},
		{OldestReview: now.Add(-6 * time.Hour)},
		{FollowUp: now},
		{Unread: true, BackoffSeconds: 3600, Checked: now.Add(-time.Hour)},
	} {
		if d := BookkeepingDecision(f, now.Add(-time.Second)); d.Admit || !d.Next.Equal(now) {
			t.Fatal(f, d)
		}
		if !BookkeepingDecision(f, now).Admit {
			t.Fatal(f)
		}
		f.Busy = true
		if BookkeepingDecision(f, now).Admit {
			t.Fatal("busy")
		}
	}
}
