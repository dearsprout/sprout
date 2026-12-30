package schedules_test

import (
	"context"
	"testing"
	"time"

	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	schedulesdata "github.com/dearsprout/sprout/internal/features/schedules/contract"
	"github.com/dearsprout/sprout/internal/runtime/job"
)

func TestIdleScheduleWakesAndDeliversOnce(t *testing.T) {
	store, parent := sqltest.Database(t)
	session, err := store.CreateSession(parent, chatdata.SessionInput{Title: "test"})
	sqltest.Require(t, err)
	ctx, cancel := context.WithCancel(parent)
	started := make(chan struct{}, 1)
	var checks job.Periodic
	checks.Register(job.Check{Name: "timed", Interval: time.Second, Watch: store.Changes.Schedule.Watch, Run: store.Tick, Next: func(ctx context.Context, at time.Time) (time.Time, error) {
		next, err := store.NextSchedule(ctx, at)
		select {
		case started <- struct{}{}:
		default:
		}
		return next, err
	}})
	done := make(chan struct{})
	go func() { checks.Run(ctx); close(done) }()
	defer func() { cancel(); <-done }()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("initial scan")
	}
	task, err := store.CreateTask(ctx, schedulesdata.Task{SessionID: session.ID, Text: "timed", Due: time.Now().UTC().Add(450 * time.Millisecond)})
	sqltest.Require(t, err)
	next, err := store.NextSchedule(ctx, time.Now())
	sqltest.Require(t, err)
	if !next.Equal(task.Due) {
		t.Fatalf("next=%v, due=%v", next, task.Due)
	}
	timer := time.NewTimer(time.Until(task.Due.Add(time.Second)))
	defer timer.Stop()
	for {
		wake := store.EventChanges()
		runs, err := store.TaskRuns(ctx, session.ID, task.ID, "", 10)
		sqltest.Require(t, err)
		if len(runs) > 0 && runs[0].DeliveryState == "delivered" {
			if len(runs) != 1 || time.Now().Before(task.Due) {
				t.Fatal("duplicate or early reminder")
			}
			t.Logf("delivery observed %v after due", time.Since(task.Due))
			break
		}
		select {
		case <-timer.C:
			t.Fatal("late reminder")
		case <-wake:
		}
	}
	// A delayed tick after resume must not replay the occurrence.
	sqltest.Require(t, store.Tick(ctx, task.Due.Add(3*time.Hour)))
	runs, err := store.TaskRuns(ctx, session.ID, task.ID, "", 10)
	sqltest.Require(t, err)
	if len(runs) != 1 {
		t.Fatal("replayed after clock advance")
	}
}
