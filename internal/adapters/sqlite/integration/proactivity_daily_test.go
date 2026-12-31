package integration_test

import (
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	sqlite "github.com/dearsprout/sprout/internal/adapters/sqlite"
	"github.com/dearsprout/sprout/internal/bootstrap/policies"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	goalsdata "github.com/dearsprout/sprout/internal/features/goals/contract"
	memorydata "github.com/dearsprout/sprout/internal/features/memory/contract"
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/job"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func observationAt(t *testing.T, s *sqlite.Store, at time.Time, admitted bool) (workdata.Work, proactivitydata.Packet) {
	t.Helper()
	ctx := t.Context()
	sqltest.Require(t, s.TickProactivityAt(ctx, []string{"fixture"}, at.UTC()))
	sqltest.Require(t, s.TickIdeasAt(ctx, []string{"fixture"}, at.UTC()))
	w, err := s.Claim(ctx, "automatic", time.Minute)
	if !admitted {
		if !errors.Is(err, job.ErrNoWork) {
			t.Fatalf("unexpected work at %s: %s %v", at, w.Kind, err)
		}
		return w, proactivitydata.Packet{}
	}
	sqltest.Require(t, err)
	p, err := s.ProactivePacket(ctx, w)
	sqltest.Require(t, err)
	return w, p
}

func TestProactivityOvernightPreservesDailyIdeaWindow(t *testing.T) {
	for _, name := range []string{"UTC", "Asia/Shanghai", "America/Los_Angeles"} {
		t.Run(name, func(t *testing.T) {
			s, ctx := sqltest.Database(t)
			primary, err := s.EnsurePrimarySession(ctx)
			sqltest.Require(t, err)
			sqltest.Require(t, s.SetSettings(ctx, primary.ID, workdata.Settings{Followups: true, TimeZone: "UTC"}))
			if name != "UTC" {
				current, err := s.UserTimeZone(ctx)
				sqltest.Require(t, err)
				_, err = s.SetUserTimeZone(ctx, name, current.Revision)
				sqltest.Require(t, err)
			}
			zone, err := time.LoadLocation(name)
			sqltest.Require(t, err)
			// Los Angeles changes to daylight saving time overnight.
			evening := time.Date(2026, 3, 6, 22, 0, 0, 0, zone)
			morning := time.Date(2026, 3, 8, 7, 0, 0, 0, zone)
			proactiveMessage(t, s, primary.ID, "evening", evening.Add(-time.Hour))
			w, p := observationAt(t, s, evening.Add(-time.Second), true)
			if admittedDay(t, s) != "2026-03-06" {
				t.Fatal(admittedDay(t, s))
			}
			sqltest.Require(t, s.FinishProactivity(ctx, w, p, proactivitydata.Proposal{}, proactivitydata.Selection{Reason: "quiet"}))
			proactiveMessage(t, s, primary.ID, "overnight", evening.Add(22*time.Hour))
			overnight, night := observationAt(t, s, evening.AddDate(0, 0, 1), true)
			if overnight.Kind != "proactivity" || admittedDay(t, s) != "" || night.TimeZone != name || night.LocalTime != evening.AddDate(0, 0, 1).Format(time.RFC3339) {
				t.Fatal("invalid overnight observation")
			}
			sqltest.Require(t, s.FinishProactivity(ctx, overnight, night, proactivitydata.Proposal{}, proactivitydata.Selection{Reason: "later", NextCheckAt: morning.Add(time.Hour).Format(time.RFC3339)}))
			observationAt(t, s, morning.Add(-time.Second), false)
			daily, next := observationAt(t, s, morning, true)
			if daily.Kind != "ideas" || admittedDay(t, s) != "2026-03-08" || next.Trigger.UserSeq <= p.Trigger.UserSeq {
				t.Fatal("overnight fact lost")
			}
		})
	}
}

func TestProactivityFrozenMessagesAndDailyCatchupAcrossRestart(t *testing.T) {
	s, ctx, w, p := proactiveFixture(t)
	at := p.ObservedAt
	firstDay := admittedDay(t, s)
	if firstDay == "" || w.Kind != "proactivity" {
		t.Fatal("first observation needs both stages")
	}
	proactiveMessage(t, s, w.SessionID, "new-weather-fact", at.Add(time.Minute))
	sqltest.Require(t, s.ValidateProactiveSources(ctx, w, p))
	search, err := s.SearchProactiveLocal(ctx, w, p, proactivitydata.LocalQuery{Kind: "messages", Text: "new-weather-fact"})
	sqltest.Require(t, err)
	if len(search.Sources) != 0 {
		t.Fatal("directed search crossed the frozen message boundary")
	}
	finish := func(w workdata.Work, p proactivitydata.Packet) {
		t.Helper()
		if w.Kind == "proactivity" && admittedDay(t, s) != "" {
			w = claimDaily(t, s, w)
		}
		if w.Kind == "ideas" {
			sqltest.Require(t, s.FinishIdeas(ctx, w, p, proactivitydata.Proposal{}, proactivitydata.Selection{Reason: "quiet"}))
			return
		}
		sqltest.Require(t, s.FinishProactivity(ctx, w, p, proactivitydata.Proposal{}, proactivitydata.Selection{Reason: "later", NextCheckAt: at.Add(50 * time.Hour).Format(time.RFC3339Nano)}))
	}
	restart := func() {
		s.Close()
		s, err = sqlite.Open(ctx, os.Getenv("SPROUT_TEST_DATABASE_PATH"), policies.New())
		sqltest.Require(t, err)
		t.Cleanup(s.Close)
		sqltest.Require(t, s.Migrate(ctx))
	}
	finish(w, p)
	restart()
	observationAt(t, s, at.Add(3*time.Hour-time.Second), false)
	chat, q := observationAt(t, s, at.Add(3*time.Hour), true)
	if admittedDay(t, s) != "" || chat.Kind != "proactivity" || q.Trigger.UserSeq <= p.Trigger.UserSeq || completedDay(t, s) != firstDay {
		t.Fatal("new fact consumed early or repeated ideas")
	}
	finish(chat, q)
	restart()
	observationAt(t, s, at.Add(8*time.Hour), false)
	daily, d := observationAt(t, s, at.Add(24*time.Hour), true)
	secondDay := admittedDay(t, s)
	if daily.Kind != "ideas" || secondDay <= firstDay || d.Trigger.UserSeq != q.Trigger.UserSeq {
		t.Fatal("pending idea day missing")
	}
	sqltest.Require(t, s.Finish(ctx, daily, "", proactivitydata.PreparationExhausted))
	restart()
	observationAt(t, s, at.Add(24*time.Hour+30*time.Minute-time.Second), false)
	retry, r := observationAt(t, s, at.Add(24*time.Hour+30*time.Minute), true)
	if retry.Kind != "ideas" || admittedDay(t, s) != secondDay {
		t.Fatal("failed idea pass consumed the day")
	}
	finish(retry, r)
	restart()
	scene, packet := observationAt(t, s, at.Add(48*time.Hour), true)
	if scene.Kind != "ideas" || packet.NewFacts || admittedDay(t, s) <= secondDay {
		t.Fatal("missing silent calendar pass")
	}
	finish(scene, packet)
	observationAt(t, s, at.Add(50*time.Hour-time.Second), false)
	due, check := observationAt(t, s, at.Add(50*time.Hour), true)
	if due.Kind != "proactivity" || check.NewFacts || !check.CheckDue || admittedDay(t, s) != "" {
		t.Fatal("standalone ideas changed chat appointment or created another daily pass")
	}
}

func TestForgottenObservationMessageStopsWork(t *testing.T) {
	s, ctx, w, p := proactiveFixture(t)
	sqltest.Require(t, s.SaveMemoryProgress(ctx, memorydata.MemoryProgress{DeleteOnly: map[int64]string{p.Trigger.UserSeq: "2026-03-07"}}))
	if err := s.ValidateProactiveSources(ctx, w, p); !errors.Is(err, recorderr.ErrConflict) {
		t.Fatalf("forgotten source retained: %v", err)
	}
	sqltest.Require(t, s.FinishProactivity(ctx, w, p, proactivitydata.Proposal{}, proactivitydata.Selection{Reason: "quiet"}))
	var reason string
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, "SELECT terminal_reason FROM work_items WHERE work_id=?", w.ID).Scan(&reason))
	if reason != proactivitydata.EvidenceChanged {
		t.Fatal(reason)
	}
}

func TestObservationKeepsRecordedGoalAndNewProgressForNextRound(t *testing.T) {
	s, ctx, w, p, _, goal := localResearchFixture(t)
	body := "Atlas project revised by the user"
	_, err := s.UpdateGoal(ctx, w.SessionID, goal.ID, goalsdata.Change{Revision: goal.Revision, Body: &body})
	sqltest.Require(t, err)
	_, err = s.AppendGoalEntry(ctx, w.SessionID, goal.ID, "fresh", "later progress")
	sqltest.Require(t, err)
	sqltest.Require(t, s.ValidateProactiveSources(ctx, w, p))
	sqltest.Require(t, s.FinishProactivity(ctx, w, p, proactivitydata.Proposal{}, proactivitydata.Selection{Reason: "quiet"}))
	var state string
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, "SELECT status FROM work_items WHERE work_id=?", w.ID).Scan(&state))
	if state != "completed" {
		t.Fatal(state)
	}
	_, next := observationAt(t, s, p.ObservedAt.Add(4*time.Hour), true)
	if next.Trigger.Goals == p.Trigger.Goals || next.Goals[0].Body != body || next.Progress[0].ID != "fresh" {
		t.Fatal("lost goal or progress")
	}
}

func TestObservationAdmissionCannotBeReplacedByCheckpoint(t *testing.T) {
	s, ctx, w, p := proactiveFixture(t)
	for _, replace := range []func(*proactivitydata.Packet){
		func(q *proactivitydata.Packet) { q.MessageThrough++ },
		func(q *proactivitydata.Packet) { q.Signature = "" },
		func(q *proactivitydata.Packet) { q.LocalResearch = &proactivitydata.LocalResearch{Version: 1} },
	} {
		changed := p
		replace(&changed)
		if err := s.ValidateProactiveSources(ctx, w, changed); !errors.Is(err, recorderr.ErrConflict) {
			t.Fatalf("changed admission accepted: %v", err)
		}
	}
}

func TestProactivityManualRequestOutsideWindow(t *testing.T) {
	s, ctx := sqltest.Database(t)
	primary, err := s.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	sqltest.Require(t, s.SetSettings(ctx, primary.ID, workdata.Settings{Followups: true, TimeZone: "UTC"}))
	zone := time.Now().UTC().Hour()
	if zone > 12 {
		zone -= 24
	}
	current, err := s.UserTimeZone(ctx)
	sqltest.Require(t, err)
	_, err = s.SetUserTimeZone(ctx, fmt.Sprintf("Etc/GMT%+d", zone), current.Revision)
	sqltest.Require(t, err)
	proactiveMessage(t, s, primary.ID, "overnight request", time.Now().Add(-time.Hour))
	automatic, p := observationAt(t, s, time.Now(), true)
	if admittedDay(t, s) != "" {
		t.Fatal("unexpected overnight ideas")
	}
	sqltest.Require(t, s.FinishProactivity(ctx, automatic, p, proactivitydata.Proposal{}, proactivitydata.Selection{Reason: "quiet"}))
	manual, err := s.Submit(ctx, workdata.Submission{SessionID: primary.ID, Text: "手动查看进展", Model: "fixture"})
	sqltest.Require(t, err)
	claimed, err := s.Claim(ctx, "user", time.Minute)
	sqltest.Require(t, err)
	if claimed.ID != manual.ID {
		t.Fatal("manual request blocked outside automatic window")
	}
	sqltest.Require(t, s.Finish(ctx, claimed, "", ""))
}

func admittedDay(t *testing.T, s *sqlite.Store) string {
	t.Helper()
	var day string
	sqltest.Require(t, s.Pool.QueryRowContext(t.Context(), "SELECT admitted_date FROM idea_schedules").Scan(&day))
	return day
}
func completedDay(t *testing.T, s *sqlite.Store) string {
	t.Helper()
	var day string
	sqltest.Require(t, s.Pool.QueryRowContext(t.Context(), "SELECT last_success_date FROM idea_schedules").Scan(&day))
	return day
}

func claimDaily(t *testing.T, s *sqlite.Store, w workdata.Work) workdata.Work {
	t.Helper()
	moved, err := s.TransferOpportunities(t.Context(), w)
	sqltest.Require(t, err)
	if !moved {
		t.Fatal("missing daily reservation")
	}
	next, err := s.Claim(t.Context(), "daily", time.Minute)
	sqltest.Require(t, err)
	if next.Kind != "ideas" || next.SessionID != w.SessionID || next.ID == w.ID {
		t.Fatal("wrong daily work")
	}
	return next
}
