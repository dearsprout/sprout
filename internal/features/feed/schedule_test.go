package feed

import (
	feeddata "github.com/dearsprout/sprout/internal/features/feed/contract"

	"testing"
	"time"
)

func TestScheduleRejectsInvalidClockAndTimeZone(t *testing.T) {
	for _, schedule := range []feeddata.Schedule{
		{Policy: "legacy", Time: "09:00", TimeZone: "UTC"},
		{Time: "9:00", TimeZone: "UTC"},
		{Time: "24:00", TimeZone: "UTC"},
		{Time: "09:00", TimeZone: "Local"},
		{Time: "09:00", TimeZone: ""},
		{Time: "09:00", TimeZone: "invalid/zone"},
	} {
		if err := schedule.Validate(); err == nil {
			t.Errorf("accepted invalid schedule: %+v", schedule)
		}
	}
}

func TestActivityFeedCandidateWindowsFollowLocalClock(t *testing.T) {
	schedule := feeddata.Schedule{Enabled: true, Policy: feeddata.ScheduleActivity, Time: "09:30", TimeZone: "Asia/Shanghai"}
	start := time.Date(2026, time.December, 3, 0, 0, 0, 0, time.FixedZone("CST", 8*60*60))
	from := start
	total, editions := 0, 0
	for {
		candidate, err := schedule.NextCandidate(from)
		if err != nil || candidate == nil {
			t.Fatalf("candidate: %+v %v", candidate, err)
		}
		if !candidate.OpensAt.Before(start.Add(24 * time.Hour)) {
			break
		}
		total++
		if candidate.Lane == feeddata.LaneEdition {
			editions++
		}
		due, err := schedule.DueCandidate(candidate.OpensAt.Add(feeddata.AdmissionWindow - time.Second))
		if err != nil || due == nil || due.Slot != candidate.Slot {
			t.Fatalf("closed prematurely: %+v %v", due, err)
		}
		expired, err := schedule.DueCandidate(candidate.ClosesAt)
		if err != nil || expired != nil {
			t.Fatalf("expired slot was due: %+v %v", expired, err)
		}
		from = candidate.OpensAt.Add(time.Minute)
	}
	if total != 24 || editions != 1 {
		t.Fatalf("candidate count=%d editions=%d", total, editions)
	}
	schedule.TimeZone = "America/New_York"
	first, err := schedule.DueCandidate(time.Date(2026, time.November, 1, 5, 31, 0, 0, time.UTC))
	if err != nil || first == nil {
		t.Fatalf("first occurrence: %+v %v", first, err)
	}
	second, err := schedule.DueCandidate(first.OpensAt.Add(time.Hour))
	if err != nil || second == nil || second.Slot != first.Slot || !second.OpensAt.Equal(first.OpensAt.Add(time.Hour)) {
		t.Fatalf("DST fold changed civil identity: first=%+v second=%+v err=%v", first, second, err)
	}
}
