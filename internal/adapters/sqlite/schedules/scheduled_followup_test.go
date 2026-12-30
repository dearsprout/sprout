package schedules_test

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	schedulesdata "github.com/dearsprout/sprout/internal/features/schedules/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/job"
)

func TestScheduledFollowupRestoresWorkAndDeliversOnce(t *testing.T) {
	s, ctx := sqltest.Database(t)
	session, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "scheduled check"})
	sqltest.Require(t, err)
	now := time.Now().UTC()
	task, err := s.CreateTask(ctx, schedulesdata.Task{SessionID: session.ID, Title: "Daily check", Text: "Check for a change", Due: now, Mode: schedulesdata.TaskFollowup, PublicResearch: true})
	sqltest.Require(t, err)
	sqltest.Require(t, s.Tick(ctx, now))
	sqltest.Require(t, s.Tick(ctx, now))
	work, err := s.Claim(ctx, "first-owner", time.Minute)
	sqltest.Require(t, err)
	if !work.Scheduled || !work.ScheduledPublicResearch || work.Kind != "research" || work.Text != task.Text {
		t.Fatalf("unexpected work: %+v", work)
	}
	sqltest.Require(t, s.ProjectPendingActivities(ctx))
	var title string
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, "SELECT presentation_json->>'name' FROM activity_threads WHERE thread_id=?", work.ID).Scan(&title))
	if title != task.Title {
		t.Fatalf("activity title %q", title)
	}
	var status string
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, "SELECT status FROM job_runs WHERE request_id=?1", work.ID).Scan(&status))
	if status != "running" {
		t.Fatalf("execution status = %s", status)
	}
	cp := json.RawMessage(`{"final":"saved decision"}`)
	sqltest.Require(t, sqltest.CommitFixture(s, ctx, work, cp))
	_, err = s.Pool.ExecContext(ctx, "UPDATE work_executions SET lease_expires_at=(strftime('%Y-%m-%d %H:%M:%f', 'now', '-1 second') || '000000+00:00') WHERE work_id=?1", work.ID)
	sqltest.Require(t, err)
	reclaimed, err := s.Claim(ctx, "replacement-owner", time.Minute)
	sqltest.Require(t, err)
	if reclaimed.ID != work.ID || reclaimed.Generation != work.Generation+1 || !reclaimed.ScheduledPublicResearch || !(reclaimed.Resume != nil && reclaimed.Resume.Cursor.Completed && reclaimed.Resume.Items[0].Text() == "saved decision") {
		t.Fatalf("reclaimed = %+v", reclaimed)
	}
	if err := s.FinishResearch(ctx, work, "stale result", "old lease"); !errors.Is(err, job.ErrLease) {
		t.Fatalf("expired worker could finish: %v", err)
	}
	sqltest.Require(t, s.FinishResearch(ctx, reclaimed, "A material update", "new information"))
	sqltest.Require(t, s.Tick(ctx, now.Add(time.Minute)))
	sqltest.Require(t, s.Tick(ctx, now.Add(time.Minute)))
	tasks, err := s.Tasks(ctx, session.ID)
	sqltest.Require(t, err)
	messages, err := s.Messages(ctx, session.ID, 20)
	sqltest.Require(t, err)
	if len(tasks) != 1 || tasks[0].State != "delivered" || len(messages) != 1 || messages[0].Text != "A material update" {
		t.Fatalf("tasks = %+v, messages = %+v", tasks, messages)
	}
	var runs int
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, "SELECT count(*) FROM job_runs WHERE job_id=?1", task.ID).Scan(&runs))
	if runs != 1 {
		t.Fatalf("duplicate runs: %d", runs)
	}

	sqltest.Require(t, s.RunTask(ctx, session.ID, task.ID, "manual-request"))
	sqltest.Require(t, s.RunTask(ctx, session.ID, task.ID, "manual-request"))
	tasks, err = s.Tasks(ctx, session.ID)
	sqltest.Require(t, err)
	if len(tasks) != 1 || tasks[0].State != "queued" {
		t.Fatalf("previous delivery masked the queued run: %+v", tasks)
	}
	manual, err := s.Claim(ctx, "manual-owner", time.Minute)
	sqltest.Require(t, err)
	sqltest.Require(t, s.CancelWork(ctx, manual.ID))
	if _, err := s.Claim(ctx, "unexpected-duplicate", time.Minute); !errors.Is(err, job.ErrNoWork) {
		t.Fatalf("manual retry queued twice: %v", err)
	}
	sqltest.Require(t, s.RunTask(ctx, session.ID, task.ID, "deliberate-rerun"))
	manual, err = s.Claim(ctx, "rerun-owner", time.Minute)
	sqltest.Require(t, err)
	sqltest.Require(t, s.FinishResearch(ctx, manual, "", "no change"))
}

func TestScheduledFollowupCancelsActiveAndQuietDelivery(t *testing.T) {
	s, ctx := sqltest.Database(t)
	session, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "cancel checks"})
	sqltest.Require(t, err)
	at := time.Now().UTC().Truncate(24 * time.Hour).Add(26 * time.Hour)
	sqltest.Require(t, s.SetSettings(ctx, session.ID, workdata.Settings{Followups: true, QuietFrom: "01:00", QuietTo: "03:00", TimeZone: "UTC"}))
	task, err := s.CreateTask(ctx, schedulesdata.Task{SessionID: session.ID, Text: "Active check", Due: at, Mode: schedulesdata.TaskFollowup, Interval: 1})
	sqltest.Require(t, err)
	sqltest.Require(t, s.Tick(ctx, at))
	sqltest.Require(t, s.Tick(ctx, at.Add(7*time.Second)))
	work, err := s.Claim(ctx, "worker", time.Minute)
	sqltest.Require(t, err)
	sqltest.Require(t, s.CancelTask(ctx, session.ID, task.ID))
	if err := s.FinishResearch(ctx, work, "Cancel lost", "new information"); !errors.Is(err, job.ErrLease) {
		t.Fatalf("cancelled worker could finish: %v", err)
	}
	if _, err := s.Claim(ctx, "extra-worker", time.Minute); !errors.Is(err, job.ErrNoWork) {
		t.Fatalf("recurrence was not coalesced: %v", err)
	}
	quiet, err := s.CreateTask(ctx, schedulesdata.Task{SessionID: session.ID, Text: "Quiet check", Due: at, Mode: schedulesdata.TaskFollowup})
	sqltest.Require(t, err)
	sqltest.Require(t, s.Tick(ctx, at))
	work, err = s.Claim(ctx, "quiet-worker", time.Minute)
	sqltest.Require(t, err)
	sqltest.Require(t, s.FinishResearch(ctx, work, "Quiet result", "new information"))
	sqltest.Require(t, s.Tick(ctx, at))
	tasks, err := s.Tasks(ctx, session.ID)
	sqltest.Require(t, err)
	for _, item := range tasks {
		if item.ID == quiet.ID {
			if item.State != "pending_delivery" {
				t.Fatalf("quiet task = %+v", item)
			}
			break
		}
	}
	sqltest.Require(t, s.CancelTask(ctx, session.ID, quiet.ID))
	sqltest.Require(t, s.Tick(ctx, at.Add(2*time.Hour)))
	messages, err := s.Messages(ctx, session.ID, 20)
	sqltest.Require(t, err)
	if len(messages) != 0 {
		t.Fatalf("cancelled check delivered: %+v", messages)
	}
}

func TestOneOffFollowupWaitsForManualRunAndExposesPendingDelivery(t *testing.T) {
	s, ctx := sqltest.Database(t)
	session, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "one-off manual overlap"})
	sqltest.Require(t, err)
	at := time.Now().UTC().Truncate(time.Second)
	sqltest.Require(t, s.SetSettings(ctx, session.ID, workdata.Settings{
		Followups: true, TimeZone: "UTC", QuietFrom: at.Add(-2 * time.Minute).Format("15:04"), QuietTo: at.Add(2 * time.Minute).Format("15:04"),
	}))
	task, err := s.CreateTask(ctx, schedulesdata.Task{SessionID: session.ID, Text: "One-off check", Due: at, Mode: schedulesdata.TaskFollowup})
	sqltest.Require(t, err)
	sqltest.Require(t, s.RunTask(ctx, session.ID, task.ID, "manual-before-schedule"))
	sqltest.Require(t, s.Tick(ctx, at))
	tasks, err := s.Tasks(ctx, session.ID)
	sqltest.Require(t, err)
	if len(tasks) != 1 || tasks[0].State != "scheduled" || tasks[0].RunState != "queued" || !tasks[0].Due.Equal(at) {
		t.Fatalf("manual run changed the original schedule: %+v", tasks)
	}
	manual, err := s.Claim(ctx, "manual", time.Minute)
	sqltest.Require(t, err)
	sqltest.Require(t, s.FinishResearch(ctx, manual, "", "nothing new"))
	sqltest.Require(t, s.Tick(ctx, at))
	scheduled, err := s.Claim(ctx, "scheduled", time.Minute)
	sqltest.Require(t, err)
	if scheduled.ID == manual.ID {
		t.Fatal("the scheduled check did not get a separate execution")
	}
	sqltest.Require(t, s.FinishResearch(ctx, scheduled, "New development", "new information"))
	sqltest.Require(t, s.Tick(ctx, at))
	sqltest.Require(t, s.RunTask(ctx, session.ID, task.ID, "manual-after-schedule"))
	manual, err = s.Claim(ctx, "manual-after", time.Minute)
	sqltest.Require(t, err)
	sqltest.Require(t, s.FinishResearch(ctx, manual, "", "nothing new"))
	tasks, err = s.Tasks(ctx, session.ID)
	sqltest.Require(t, err)
	if len(tasks) != 1 || tasks[0].State != "pending_delivery" {
		t.Fatalf("manual run masked pending delivery: %+v", tasks)
	}
	sqltest.Require(t, s.CancelTask(ctx, session.ID, task.ID))
	sqltest.Require(t, s.Tick(ctx, at.Add(2*time.Hour)))
	messages, err := s.Messages(ctx, session.ID, 20)
	sqltest.Require(t, err)
	if len(messages) != 0 {
		t.Fatalf("cancelled result delivered: %+v", messages)
	}
}

func TestScheduledFollowupCanUseMillisecondOfPriorManualRun(t *testing.T) {
	s, ctx := sqltest.Database(t)
	session, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "reschedule at occupied slot"})
	sqltest.Require(t, err)
	now := time.Now().UTC()
	task, err := s.CreateTask(ctx, schedulesdata.Task{SessionID: session.ID, Text: "Review progress", Due: now.Add(time.Hour), Mode: schedulesdata.TaskFollowup})
	sqltest.Require(t, err)
	sqltest.Require(t, s.RunTask(ctx, session.ID, task.ID, "manual"))
	manual, err := s.Claim(ctx, "worker", time.Minute)
	sqltest.Require(t, err)
	sqltest.Require(t, s.Finish(ctx, manual, "", "manual failure"))
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, "SELECT scheduled_at FROM job_runs WHERE request_id=?1", manual.ID).Scan(common.TimeInto(&task.Due)))
	_, err = s.UpdateTask(ctx, task)
	sqltest.Require(t, err)
	sqltest.Require(t, s.Tick(ctx, task.Due.Add(time.Second)))
	scheduled, err := s.Claim(ctx, "worker", time.Minute)
	sqltest.Require(t, err)
	sqltest.Require(t, s.FinishResearch(ctx, scheduled, "", "no change"))
	var slots int
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, "SELECT count(DISTINCT scheduled_at) FROM job_runs WHERE job_id=?1", task.ID).Scan(&slots))
	if slots != 2 {
		t.Fatalf("expected manual and scheduled runs, slots=%d", slots)
	}
}

func TestOneOffFollowupShowsLatestCompletionEvenAfterOriginalDueTime(t *testing.T) {
	s, ctx := sqltest.Database(t)
	session, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "completion order"})
	sqltest.Require(t, err)
	now := time.Now().UTC()
	task, err := s.CreateTask(ctx, schedulesdata.Task{
		SessionID: session.ID, Text: "Check latest work", Due: now.Add(-time.Minute), Mode: schedulesdata.TaskFollowup,
	})
	sqltest.Require(t, err)
	sqltest.Require(t, s.RunTask(ctx, session.ID, task.ID, "manual"))
	manual, err := s.Claim(ctx, "worker", time.Minute)
	sqltest.Require(t, err)
	sqltest.Require(t, s.Finish(ctx, manual, "", "manual failure"))
	sqltest.Require(t, s.Tick(ctx, now.Add(time.Second)))
	scheduled, err := s.Claim(ctx, "worker", time.Minute)
	sqltest.Require(t, err)
	sqltest.Require(t, s.FinishResearch(ctx, scheduled, "Later result", "new information"))
	sqltest.Require(t, s.Tick(ctx, now.Add(time.Second)))
	tasks, err := s.Tasks(ctx, session.ID)
	sqltest.Require(t, err)
	if len(tasks) != 1 || tasks[0].State != "delivered" {
		t.Fatalf("earlier failure masked the later completion: %+v", tasks)
	}
}
