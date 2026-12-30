package schedules_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	sqlite "github.com/dearsprout/sprout/internal/adapters/sqlite"
	"github.com/dearsprout/sprout/internal/bootstrap/policies"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	schedulesdata "github.com/dearsprout/sprout/internal/features/schedules/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	server "github.com/dearsprout/sprout/internal/transport/http"
)

func TestLimitedReminderKeepsLastDeliveryAndAllowsManualRun(t *testing.T) {
	s, ctx := sqltest.Database(t)
	session, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "有次数上限的提醒", Kind: chatdata.SessionSideChat})
	sqltest.Require(t, err)
	due := time.Now().UTC().Add(time.Minute).Truncate(time.Millisecond)
	quietFrom, quietTo := due.Add(-3*time.Minute), due.Add(18*time.Minute)
	sqltest.Require(t, s.SetSettings(ctx, session.ID, workdata.Settings{Followups: true, TimeZone: "UTC",
		QuietFrom: quietFrom.Format("15:04"), QuietTo: quietTo.Format("15:04")}))
	input := schedulesdata.Task{ID: recorderr.NewID(), SessionID: session.ID, Text: "保存原有提醒正文",
		Due: due, Interval: 300, MaxRuns: 3}
	task, err := s.CreateTask(ctx, input)
	sqltest.Require(t, err)
	if task.MaxRuns != 3 || task.ScheduledRuns != 0 {
		t.Fatalf("created schedule = %+v", task)
	}
	replay, err := s.CreateTask(ctx, input)
	sqltest.Require(t, err)
	if replay.ID != task.ID || replay.MaxRuns != 3 {
		t.Fatalf("create replay changed task: %+v", replay)
	}
	conflicting := input
	conflicting.MaxRuns = 4
	if _, err := s.CreateTask(ctx, conflicting); !errors.Is(err, recorderr.ErrConflict) {
		t.Fatalf("same ID with another run limit = %v", err)
	}
	changed := task
	changed.Interval, changed.MaxRuns = 0, 0
	if _, err := s.UpdateTask(ctx, changed); !errors.Is(err, recorderr.ErrInvalid) {
		t.Fatalf("cadence edit silently removed run limit: %v", err)
	}
	legacy, err := s.CreateTask(ctx, schedulesdata.Task{SessionID: session.ID, Text: "原周期提醒", Due: due, Interval: 300})
	sqltest.Require(t, err)

	// A reopened Store and simultaneous ticks model independent daemon processes
	// against the same persisted occurrence and transaction lock.
	reopened, err := sqlite.Open(ctx, os.Getenv("SPROUT_TEST_DATABASE_PATH"), policies.New())
	sqltest.Require(t, err)
	t.Cleanup(reopened.Close)
	for i := range 4 {
		at := due.Add(time.Duration(i) * 5 * time.Minute)
		first := make(chan error, 1)
		go func() { first <- s.Tick(ctx, at) }()
		sqltest.Require(t, reopened.Tick(ctx, at))
		sqltest.Require(t, <-first)
	}

	task, err = reopened.Task(ctx, session.ID, task.ID)
	sqltest.Require(t, err)
	runs, err := s.TaskRuns(ctx, session.ID, task.ID, "", 20)
	sqltest.Require(t, err)
	if task.State != "pending_delivery" || task.ScheduledRuns != 3 || !task.Due.Equal(due.Add(10*time.Minute)) || len(runs) != 3 {
		t.Fatalf("exhausted schedule = %+v, runs = %+v", task, runs)
	}
	for i, run := range runs {
		at := due.Add(time.Duration(2-i) * 5 * time.Minute)
		if run.Trigger != "scheduled" || run.State != "succeeded" || run.DeliveryState != "pending" || !run.ScheduledFor.Equal(at) {
			t.Fatalf("quiet window lost an occurrence: %+v", run)
		}
	}
	legacyRuns, err := s.TaskRuns(ctx, session.ID, legacy.ID, "", 20)
	sqltest.Require(t, err)
	legacy, err = s.Task(ctx, session.ID, legacy.ID)
	sqltest.Require(t, err)
	if legacy.MaxRuns != 0 || legacy.ScheduledRuns != 0 || legacy.State != "scheduled" || len(legacyRuns) != 4 {
		t.Fatalf("old repeating schedule changed: %+v, runs = %+v", legacy, legacyRuns)
	}
	if _, err := s.SetTaskPaused(ctx, session.ID, task.ID, false); !errors.Is(err, recorderr.ErrConflict) {
		t.Fatalf("exhausted schedule was resumed: %v", err)
	}

	sqltest.Require(t, s.SetSettings(ctx, session.ID, workdata.Settings{Followups: true, TimeZone: "UTC"}))
	sqltest.Require(t, s.Tick(ctx, due.Add(19*time.Minute)))
	runs, err = s.TaskRuns(ctx, session.ID, task.ID, "", 20)
	sqltest.Require(t, err)
	for _, run := range runs {
		if run.DeliveryState != "delivered" {
			t.Fatalf("stopping the schedule cancelled its delivery: %+v", run)
		}
	}
	sqltest.Require(t, s.RunTask(ctx, session.ID, task.ID, "finite-manual"))
	sqltest.Require(t, s.RunTask(ctx, session.ID, task.ID, "finite-manual"))
	task, err = s.Task(ctx, session.ID, task.ID)
	sqltest.Require(t, err)
	runs, err = s.TaskRuns(ctx, session.ID, task.ID, "", 20)
	sqltest.Require(t, err)
	if task.ScheduledRuns != 3 || task.State == "scheduled" || len(runs) != 4 {
		t.Fatalf("manual run changed automatic count: %+v, runs = %+v", task, runs)
	}
}

func TestLimitedFollowupCountsSkippedAndFailedOccurrences(t *testing.T) {
	s, ctx := sqltest.Database(t)
	session, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "有次数上限的跟进", Kind: chatdata.SessionSideChat})
	sqltest.Require(t, err)
	due := time.Now().UTC().Add(time.Minute).Truncate(time.Millisecond)
	task, err := s.CreateTask(ctx, schedulesdata.Task{SessionID: session.ID, Text: "仅检查当前材料",
		Due: due, Interval: 300, MaxRuns: 3, Mode: schedulesdata.TaskFollowup})
	sqltest.Require(t, err)

	tick := func(minutes int) {
		t.Helper()
		sqltest.Require(t, s.Tick(ctx, due.Add(time.Duration(minutes)*time.Minute)))
	}
	claim := func(id string) workdata.Work {
		t.Helper()
		_, err := s.Pool.ExecContext(ctx, `UPDATE work_items SET priority=100000 WHERE work_id=?1`, id)
		sqltest.Require(t, err)
		work, err := s.Claim(ctx, "limited-followup-test", time.Minute)
		sqltest.Require(t, err)
		if work.ID != id {
			t.Fatalf("claimed %s, want %s", work.ID, id)
		}
		return work
	}

	tick(0)
	runs, err := s.TaskRuns(ctx, session.ID, task.ID, "", 20)
	sqltest.Require(t, err)
	if len(runs) != 1 || runs[0].WorkID == "" {
		t.Fatalf("first occurrence not admitted: %+v", runs)
	}
	one := claim(runs[0].WorkID)
	if err := s.RunTask(ctx, session.ID, task.ID, "while-active"); !errors.Is(err, recorderr.ErrConflict) {
		t.Fatalf("follow-up accepted a concurrent manual run: %v", err)
	}
	tick(5)
	tick(5)
	sqltest.Require(t, s.FinishResearch(ctx, one, "", "no new material"))
	tick(10)
	runs, err = s.TaskRuns(ctx, session.ID, task.ID, "", 20)
	sqltest.Require(t, err)
	task, err = s.Task(ctx, session.ID, task.ID)
	sqltest.Require(t, err)
	if len(runs) != 3 || task.ScheduledRuns != 3 || task.State == "scheduled" ||
		runs[0].State != "queued" || runs[0].WorkID == "" ||
		runs[1].State != "skipped" || runs[1].SkipReason != "previous_run_active" || runs[1].WorkID != "" ||
		runs[2].State != "succeeded" || runs[2].DeliveryState != "quiet" {
		t.Fatalf("queued, busy and quiet states converged incorrectly: %+v, runs = %+v", task, runs)
	}
	last := claim(runs[0].WorkID)
	sqltest.Require(t, s.Finish(ctx, last, "", "controlled model failure"))
	tick(15)
	tick(45)
	runs, err = s.TaskRuns(ctx, session.ID, task.ID, "", 20)
	sqltest.Require(t, err)
	if len(runs) != 3 || runs[0].State != "failed" || runs[0].DeliveryState != "" || runs[0].SkipReason != "" {
		t.Fatalf("failed final occurrence opened another slot: %+v", runs)
	}
	messages, err := s.Messages(ctx, session.ID, 20)
	sqltest.Require(t, err)
	if len(messages) != 0 {
		t.Fatalf("skipped, quiet or failed occurrence emitted a chat message")
	}
}

func TestLimitedCalendarSettlesMissedSlotsWithoutCatchup(t *testing.T) {
	s, ctx := sqltest.Database(t)
	session, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "固定次数的日历计划", Kind: chatdata.SessionSideChat})
	sqltest.Require(t, err)
	due := time.Now().UTC().Truncate(5 * time.Minute).Add(5 * time.Minute)
	api := server.New(s, server.Config{})
	post := func(limit string, code int) schedulesdata.Task {
		t.Helper()
		body := fmt.Sprintf(`{"sessionId":%q,"text":"限定次数","dueAt":%q,"cron":"*/5 * * * *","timeZone":"UTC","maxRuns":%s}`,
			session.ID, due.Format(time.RFC3339), limit)
		req := httptest.NewRequest(http.MethodPost, "http://localhost/api/v1/tasks", strings.NewReader(body)).WithContext(ctx)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		api.ServeHTTP(rec, req)
		if rec.Code != code {
			t.Fatalf("create finite cron = %d, want %d: %s", rec.Code, code, rec.Body)
		}
		var result schedulesdata.Task
		if code == http.StatusCreated {
			sqltest.Require(t, json.Unmarshal(rec.Body.Bytes(), &result))
		}
		return result
	}
	post("0", http.StatusBadRequest)
	task := post("3", http.StatusCreated)
	for range 4 {
		sqltest.Require(t, s.Tick(ctx, due.Add(25*time.Minute)))
	}
	runs, err := s.TaskRuns(ctx, session.ID, task.ID, "", 20)
	sqltest.Require(t, err)
	task, err = s.Task(ctx, session.ID, task.ID)
	sqltest.Require(t, err)
	if len(runs) != 3 || task.State != "done" || task.ScheduledRuns != 3 || task.MaxRuns != 3 {
		t.Fatalf("missed calendar budget = %+v, runs = %+v", task, runs)
	}
	for i, run := range runs {
		if run.State != "skipped" || run.SkipReason != "schedule_missed" || run.DeliveryState != "" ||
			!run.ScheduledFor.Equal(due.Add(time.Duration(2-i)*5*time.Minute)) {
			t.Fatalf("missed slot did not settle without delivery: %+v", run)
		}
	}
}
