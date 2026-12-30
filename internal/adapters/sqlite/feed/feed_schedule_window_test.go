package feed_test

import (
	"context"
	"testing"
	"time"

	sqlite "github.com/dearsprout/sprout/internal/adapters/sqlite"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	feeddata "github.com/dearsprout/sprout/internal/features/feed/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func TestFeedScheduleRecoversBusyWindowWithoutDuplicate(t *testing.T) {
	store, ctx := sqltest.Database(t)
	useActivityFeedScheduleForTest(t, store, ctx)
	session, err := store.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	models := []string{"fixture"}
	due := time.Now().UTC().Truncate(time.Minute).Add(20 * time.Minute)
	_, err = store.SetFeedSchedule(ctx, feeddata.Schedule{Enabled: true, Time: due.Format("15:04"), TimeZone: "UTC"})
	sqltest.Require(t, err)
	blocker, err := store.SubmitFeedRun(ctx, feeddata.RunRequest{ID: "manual-blocker", SessionID: session.ID, Model: "fixture", Instruction: "Draft a brief from this material."})
	sqltest.Require(t, err)
	work, err := store.Claim(ctx, "manual-owner", time.Minute)
	sqltest.Require(t, err)
	if work.ID != blocker.ID {
		t.Fatalf("wrong blocker %+v", work)
	}
	sqltest.Require(t, store.TickFeedAt(ctx, models, func() time.Time { return due }))
	info, err := store.FeedStatus(ctx, true)
	sqltest.Require(t, err)
	if info.LastScheduleSlot == nil || info.LastScheduleSlot.Status != "waiting" || info.LastScheduleSlot.Reason != "higher_priority_work" {
		t.Fatalf("busy window missing from status %+v", info.LastScheduleSlot)
	}
	sqltest.Require(t, store.Finish(ctx, work, "", "fixture ended without publishing"))
	at := due.Add(5 * time.Minute)
	sqltest.Require(t, store.TickFeedAt(ctx, models, func() time.Time { return at }))
	info, err = store.FeedStatus(ctx, true)
	sqltest.Require(t, err)
	if info.LastScheduleSlot == nil || info.LastScheduleSlot.Status != "admitted" || info.ActiveRun == nil || info.ActiveRun.Trigger != feeddata.TriggerScheduled {
		t.Fatalf("did not recover valid window %+v", info)
	}
	work, err = store.Claim(ctx, "scheduled-owner", time.Minute)
	sqltest.Require(t, err)
	sqltest.Require(t, store.Finish(ctx, work, "", "fixture ended without publishing"))
	sqltest.Require(t, store.TickFeedAt(ctx, models, func() time.Time { return at.Add(time.Minute) }))
	runs, err := store.FeedRuns(ctx)
	sqltest.Require(t, err)
	if len(runs) != 2 {
		t.Fatalf("window was reused %+v", runs)
	}
}

func TestFeedActivityPolicyHonorsQuietWire(t *testing.T) {
	store, ctx := sqltest.Database(t)
	useActivityFeedScheduleForTest(t, store, ctx)
	_, err := store.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	// Use a future synthetic morning so hours and date do not depend on the
	// wall clock running the test.
	tomorrow := time.Now().UTC().AddDate(0, 0, 1)
	due := time.Date(tomorrow.Year(), tomorrow.Month(), tomorrow.Day(), 11, 30, 0, 0, time.UTC)
	models := []string{"fixture"}
	_, err = store.SetFeedBrief(ctx, "只看 Rust 编译器发布", "zh-CN")
	sqltest.Require(t, err)
	sqltest.Require(t, store.TickFeedAt(ctx, models, time.Now))
	brief, err := store.Claim(ctx, "brief-owner", time.Minute)
	sqltest.Require(t, err)
	sqltest.Require(t, store.Finish(ctx, brief, "", "fixture ended without publishing"))
	old, err := store.SetFeedSchedule(ctx, feeddata.Schedule{Enabled: true, Time: "09:30", TimeZone: "UTC"})
	sqltest.Require(t, err)
	next, err := store.SetFeedSchedule(ctx, feeddata.Schedule{Enabled: true, Time: old.Time, TimeZone: old.TimeZone, Revision: old.Revision, Policy: feeddata.ScheduleActivity})
	sqltest.Require(t, err)
	sqltest.Require(t, store.TickFeedAt(ctx, models, func() time.Time { return due.Add(time.Minute) }))
	wire, err := store.Claim(ctx, "scheduled-wire-owner", time.Minute)
	sqltest.Require(t, err)
	if wire.Kind != feeddata.WorkKind {
		t.Fatalf("unexpected work type %+v", wire)
	}
	plan, err := store.FeedEditorialPlan(ctx, wire)
	sqltest.Require(t, err)
	if plan.ScheduledLane != feeddata.LaneWire {
		t.Fatalf("wrong quiet lane %+v", plan)
	}
	if _, err := store.SetFeedSchedule(ctx, feeddata.Schedule{Enabled: false, Time: next.Time, TimeZone: next.TimeZone, Revision: next.Revision}); err != nil {
		t.Fatal(err)
	}
	paused, err := store.FeedSchedule(ctx)
	sqltest.Require(t, err)
	if paused.Enabled || paused.Policy != feeddata.ScheduleActivity {
		t.Fatalf("pause lost the configured policy %+v", paused)
	}
	if _, err := store.Submit(ctx, workdata.Submission{Kind: feeddata.WireWorkKind}); err != recorderr.ErrInvalid {
		t.Fatalf("internal wire work leaked into generic submission %v", err)
	}
}

func useActivityFeedScheduleForTest(t *testing.T, store *sqlite.Store, ctx context.Context) {
	t.Helper()
	// These tests exercise the explicitly configured activity policy, not the
	// default system policy and its randomized phase.
	_, err := store.Pool.ExecContext(ctx, `UPDATE feed_schedule SET policy='activity' WHERE singleton`)
	sqltest.Require(t, err)
}

func pauseFeedScheduleForTest(t *testing.T, store *sqlite.Store, ctx context.Context) {
	t.Helper()
	useActivityFeedScheduleForTest(t, store, ctx)
	schedule, err := store.FeedSchedule(ctx)
	sqltest.Require(t, err)
	schedule.Enabled = false
	_, err = store.SetFeedSchedule(ctx, schedule)
	sqltest.Require(t, err)
}

func TestFeedScheduleCoalescesPendingBriefWithDueEdition(t *testing.T) {
	store, ctx := sqltest.Database(t)
	useActivityFeedScheduleForTest(t, store, ctx)
	_, err := store.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	due := time.Now().UTC().Truncate(time.Minute).Add(20 * time.Minute)
	_, err = store.SetFeedSchedule(ctx, feeddata.Schedule{Enabled: true, Time: due.Format("15:04"), TimeZone: "UTC"})
	sqltest.Require(t, err)
	prefs, err := store.SetFeedBrief(ctx, "只看 Rust 编译器发布", "zh-CN")
	sqltest.Require(t, err)
	sqltest.Require(t, store.TickFeedAt(ctx, []string{"fixture"}, func() time.Time { return due.Add(time.Minute) }))
	status, err := store.FeedStatus(ctx, true)
	sqltest.Require(t, err)
	if status.PendingBriefRevision != nil || status.ActiveRun == nil || status.ActiveRun.Trigger != feeddata.TriggerScheduled ||
		status.ActiveRun.PromptRevision == nil || *status.ActiveRun.PromptRevision != prefs.Revision {
		t.Fatalf("scheduled window and new brief did not share one frozen run: %+v", status)
	}
	runs, err := store.FeedRuns(ctx)
	sqltest.Require(t, err)
	if len(runs) != 1 {
		t.Fatalf("signals produced separate runs: %+v", runs)
	}
}
