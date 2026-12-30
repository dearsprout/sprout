package feed

import (
	feeddata "github.com/dearsprout/sprout/internal/features/feed/contract"

	"testing"
	"time"
)

func TestNextFeedSlotAcrossDaylightSaving(t *testing.T) {
	schedule := feeddata.Schedule{Enabled: true, Policy: feeddata.ScheduleActivity, Time: "02:30", TimeZone: "America/New_York"}
	nextEdition := func(from time.Time) (time.Time, string, error) {
		for {
			candidate, err := schedule.NextCandidate(from)
			if err != nil || candidate == nil {
				return time.Time{}, "", err
			}
			if candidate.Lane == feeddata.LaneEdition {
				return candidate.OpensAt, candidate.Slot, nil
			}
			from = candidate.OpensAt.Add(time.Minute)
		}
	}
	beforeSpring := time.Date(2026, time.March, 8, 6, 0, 0, 0, time.UTC)
	at, _, err := nextEdition(beforeSpring)
	want := time.Date(2026, time.March, 9, 6, 30, 0, 0, time.UTC)
	if err != nil || !at.Equal(want) {
		t.Fatalf("across skipped minute next=%v want=%v err=%v", at, want, err)
	}
	schedule.Time = "01:30"
	beforeFall := time.Date(2026, time.November, 1, 5, 29, 0, 0, time.UTC)
	first, firstSlot, err := nextEdition(beforeFall)
	if err != nil || !first.Equal(beforeFall.Add(time.Minute)) {
		t.Fatalf("first repeated time=%v err=%v", first, err)
	}
	second, secondSlot, err := nextEdition(beforeFall.Add(time.Hour))
	if err != nil || !second.Equal(first.Add(time.Hour)) || secondSlot != firstSlot {
		t.Fatalf("second repeated time=%v, slots %q/%q err=%v", second, firstSlot, secondSlot, err)
	}
}
