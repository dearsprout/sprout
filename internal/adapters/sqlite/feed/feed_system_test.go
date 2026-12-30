package feed_test

import (
	"testing"
	"time"

	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	"github.com/dearsprout/sprout/internal/features/feed"
	feeddata "github.com/dearsprout/sprout/internal/features/feed/contract"
)

func TestFeedDefaultSystemScheduleAdmitsSignalFreeReader(t *testing.T) {
	s, ctx := sqltest.Database(t)
	schedule, err := s.FeedSchedule(ctx)
	sqltest.Require(t, err)
	if !schedule.Enabled || schedule.Policy != feeddata.ScheduleSystem || schedule.Revision != 0 {
		t.Fatalf("schema default is not system-owned and enabled: %+v", schedule)
	}
	sqltest.Require(t, s.ConfigureFeedSystem(ctx, feeddata.SystemConfiguration{}))
	_, err = s.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	snapshot, err := s.FeedSnapshot(ctx, nil, 50)
	sqltest.Require(t, err)
	if len(snapshot.Posts) == 0 {
		t.Fatal("new reader has no bundled introduction posts")
	}
	for _, post := range snapshot.Posts {
		if post.Origin != "intro" {
			t.Fatalf("new reader unexpectedly has generated content: %+v", post)
		}
	}
	schedule, err = s.FeedSchedule(ctx)
	sqltest.Require(t, err)
	tomorrow := time.Now().UTC().Truncate(24 * time.Hour).Add(24 * time.Hour)
	for _, slot := range []struct {
		hour time.Duration
		lane string
	}{{9, feeddata.LaneEdition}, {13, feeddata.LanePulse}} {
		candidate, err := schedule.NextCandidate(tomorrow.Add(slot.hour * time.Hour))
		sqltest.Require(t, err)
		if candidate == nil || candidate.Lane != slot.lane {
			t.Fatalf("missing %s candidate: %+v", slot.lane, candidate)
		}
		tick := func() time.Time { return candidate.OpensAt }
		sqltest.Require(t, s.TickFeedAt(ctx, nil, tick))
		status, err := s.FeedStatus(ctx, false)
		sqltest.Require(t, err)
		if status.ActiveRun != nil || status.LastScheduleSlot == nil || status.LastScheduleSlot.Reason != "model_unavailable" {
			t.Fatalf("unexpected hold: %+v", status)
		}
		sqltest.Require(t, s.TickFeedAt(ctx, []string{"fixture"}, tick))
		status, err = s.FeedStatus(ctx, true)
		sqltest.Require(t, err)
		if status.ActiveRun == nil || status.LastScheduleSlot == nil || status.LastScheduleSlot.Status != "admitted" || status.LastScheduleSlot.Lane != slot.lane {
			t.Fatalf("missing %s admission: %+v", slot.lane, status)
		}
		work := sqltest.LeaseFeed(t, s, *status.ActiveRun)
		sqltest.Require(t, s.Finish(ctx, work, "", "fixture stopped before publication"))
	}
}

func TestFeedSystemVisitWithoutSignals(t *testing.T) {
	s, ctx := sqltest.Database(t)
	sqltest.TaskMovePrimary(t, s)
	// Skip the edition so no scheduled job is due within the visit cooldown.
	sqltest.Require(t, s.ConfigureFeedSystem(ctx, feeddata.SystemConfiguration{Controls: &feeddata.SystemControls{EditionsPaused: true}}))
	at := time.Now().UTC().AddDate(0, 0, 1).Truncate(24 * time.Hour).Add(9 * time.Hour)
	f := feeddata.VisitFacts{System: true, Models: true, Signals: feeddata.SystemSignals{MainReplying: true}}
	if d := feed.VisitDecision(f, at); d.Admit || d.Reason != "main_chat_in_progress" {
		t.Fatal(d)
	}
	visit, err := s.VisitFeedAt(ctx, []string{"fixture"}, "", func() time.Time { return at })
	sqltest.Require(t, err)
	if !visit.Admitted || visit.Run == nil || visit.Run.Trigger != feeddata.TriggerVisit {
		t.Fatalf("first visit: %+v", visit)
	}
}

func TestFeedDefaultConfigurationIsIdempotentAndKeepsOperatorPause(t *testing.T) {
	s, ctx := sqltest.Database(t)
	_, err := s.SetUserTimeZone(ctx, "Europe/Paris", 0)
	sqltest.Require(t, err)
	_, err = s.Pool.ExecContext(ctx, `UPDATE feed_schedule SET is_enabled=0,policy='activity',local_time='13:20',time_zone='Europe/Paris' WHERE singleton`)
	sqltest.Require(t, err)
	_, err = s.Pool.ExecContext(ctx, `UPDATE feed_settings SET controls_json='{"oneSignalStarts":true,"disabled":true}' WHERE singleton`)
	sqltest.Require(t, err)
	sqltest.Require(t, s.ConfigureFeedSystem(ctx, feeddata.SystemConfiguration{}))
	state, _, err := s.FeedSystemState(ctx)
	sqltest.Require(t, err)
	if state.Controls == nil || !state.Controls.Disabled {
		t.Fatal("stored operator pause missing")
	}
	first, err := s.FeedSchedule(ctx)
	sqltest.Require(t, err)
	if !first.Enabled || first.Policy != feeddata.ScheduleSystem || first.Time != "13:20" || first.TimeZone != "Europe/Paris" {
		t.Fatalf("system defaults lost stored configuration: %+v", first)
	}
	sqltest.Require(t, s.ConfigureFeedSystem(ctx, feeddata.SystemConfiguration{}))
	again, err := s.FeedSchedule(ctx)
	sqltest.Require(t, err)
	if first != again {
		t.Fatalf("restart rewrote unchanged schedule: %+v / %+v", first, again)
	}
	var paused bool
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT json_extract(controls_json,'$.disabled') FROM feed_settings WHERE singleton`).Scan(&paused))
	if !paused {
		t.Fatal("default startup cleared operator pause")
	}
	changed := again
	changed.Enabled = false
	if _, err := s.SetFeedSchedule(ctx, changed); err == nil {
		t.Fatal("reader changed system-owned timing")
	}
}

func TestFeedSystemColdStartBranches(t *testing.T) {
	for _, test := range []struct {
		name     string
		signals  feeddata.SystemSignals
		controls feeddata.SystemControls
		early    bool
		reason   string
	}{
		{"no signals", feeddata.SystemSignals{}, feeddata.SystemControls{}, false, ""},
		{"reply in progress", feeddata.SystemSignals{MainReplying: true}, feeddata.SystemControls{}, false, "cold_start_chat_reply_in_progress"},
		{"early waits", feeddata.SystemSignals{Main5d: true}, feeddata.SystemControls{}, true, "phase_pending"},
		{"two families release early", feeddata.SystemSignals{Main5d: true, Read7d: true}, feeddata.SystemControls{}, true, ""},
		{"existing post keeps phase", feeddata.SystemSignals{HasPost: true, Main5d: true, Read7d: true}, feeddata.SystemControls{}, true, "phase_pending"},
		{"holdout still applies", feeddata.SystemSignals{Main5d: true, Read7d: true}, feeddata.SystemControls{Holdout: true}, true, "long_term_holdout"},
	} {
		t.Run(test.name, func(t *testing.T) {
			lane, reason := feed.EvaluateSystemSlot(feeddata.ScheduleCandidate{Lane: feeddata.LaneEdition, Early: test.early}, test.signals, test.controls)
			if reason != test.reason || (reason == "" && lane != feeddata.LaneEdition) {
				t.Fatalf("lane=%q reason=%q; want reason %q", lane, reason, test.reason)
			}
		})
	}
}

func TestFeedSystemInactiveReaderAfterPublication(t *testing.T) {
	c := feeddata.ScheduleCandidate{Lane: feeddata.LanePulse, LocalDay: "2026-01-01"}
	for _, want := range []string{"activity_tier_hold", "quiet_alternate_day"} {
		_, reason := feed.EvaluateSystemSlot(c, feeddata.SystemSignals{HasPost: true}, feeddata.SystemControls{})
		if reason != want {
			t.Fatalf("day %s: got %q, want %q", c.LocalDay, reason, want)
		}
		c.LocalDay = "2026-01-02"
	}
}
