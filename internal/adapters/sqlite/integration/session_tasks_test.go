package integration_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	schedulesdata "github.com/dearsprout/sprout/internal/features/schedules/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	server "github.com/dearsprout/sprout/internal/transport/http"
)

func TestArchiveSideChatMovesTasksAndPendingDelivery(t *testing.T) {
	s, ctx := sqltest.Database(t)
	primary := sqltest.TaskMovePrimary(t, s)
	source, err := s.CreateSession(ctx, chatdata.SessionInput{Kind: chatdata.SessionSideChat})
	sqltest.Require(t, err)
	due := time.Now().UTC().Truncate(time.Second).Add(15 * time.Second)
	sqltest.Require(t, s.SetSettings(ctx, source.ID, workdata.Settings{TimeZone: "UTC", Followups: false,
		QuietFrom: due.Add(-time.Minute).Format("15:04"), QuietTo: due.Add(time.Minute).Format("15:04")}))
	once, err := s.CreateTask(ctx, schedulesdata.Task{SessionID: source.ID, Due: due, Text: "Move this one-time reminder"})
	sqltest.Require(t, err)
	interval, err := s.CreateTask(ctx, schedulesdata.Task{SessionID: source.ID, Due: due.Add(time.Hour), Interval: 300, Text: "Move this recurring reminder"})
	sqltest.Require(t, err)
	paused, err := s.CreateTask(ctx, schedulesdata.Task{SessionID: source.ID, Due: due.Add(time.Hour), Mode: schedulesdata.TaskFollowup, Text: "Keep this manually paused"})
	sqltest.Require(t, err)
	paused, err = s.SetTaskPaused(ctx, source.ID, paused.ID, true)
	sqltest.Require(t, err)
	cancelled, err := s.CreateTask(ctx, schedulesdata.Task{SessionID: source.ID, Due: due.Add(time.Hour), Text: "Leave cancelled history here"})
	sqltest.Require(t, err)
	sqltest.Require(t, s.CancelTask(ctx, source.ID, cancelled.ID))
	sqltest.Require(t, s.Tick(ctx, due))
	waiting, err := s.Task(ctx, source.ID, once.ID)
	sqltest.Require(t, err)
	if waiting.State != "pending_delivery" {
		t.Fatalf("one-time reminder must have an outstanding delivery: %+v", waiting)
	}
	previous, err := s.TaskRuns(ctx, source.ID, once.ID, "", 5)
	sqltest.Require(t, err)
	if len(previous) != 1 || previous[0].DeliveryState != "pending" {
		t.Fatalf("unexpected one-time history: %+v", previous)
	}

	api := server.New(s, server.Config{})
	request := func(method, path, input string, expected int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, "http://localhost"+path, strings.NewReader(input)).WithContext(ctx)
		req.Header.Set("Content-Type", "application/json")
		res := httptest.NewRecorder()
		api.ServeHTTP(res, req)
		if res.Code != expected {
			t.Fatalf("%s %s: status %d, want %d: %s", method, path, res.Code, expected, res.Body)
		}
		return res
	}
	capabilities := request(http.MethodGet, "/api/v1/sessions/capabilities", "", http.StatusOK)
	var advertised struct{ ArchiveMovesTasksToPrimary bool }
	sqltest.Require(t, json.Unmarshal(capabilities.Body.Bytes(), &advertised))
	if !advertised.ArchiveMovesTasksToPrimary {
		t.Fatal("task move capability was not enabled")
	}
	path := "/api/v1/sessions/" + source.ID
	request(http.MethodPatch, path, `{"archived":true}`, http.StatusOK)
	for _, original := range []schedulesdata.Task{waiting, interval, paused} {
		taskPath := "/api/v1/tasks/" + original.ID + "?sessionId="
		res := request(http.MethodGet, taskPath+primary.ID, "", http.StatusOK)
		var moved server.Task
		sqltest.Require(t, json.Unmarshal(res.Body.Bytes(), &moved))
		original.SessionID = primary.ID
		if !moved.Due.Equal(original.Due) {
			t.Fatalf("task due time changed: %v, want %v", moved.Due, original.Due)
		}
		moved.Due = original.Due
		if schedulesdata.Task(moved) != original {
			t.Fatalf("task metadata changed: %+v, want %+v", moved, original)
		}
		request(http.MethodGet, taskPath+source.ID, "", http.StatusNotFound)
	}
	request(http.MethodGet, "/api/v1/tasks/"+cancelled.ID+"?sessionId="+source.ID, "", http.StatusOK)
	oldEvents, err := s.Events(ctx, source.ID, 0, 100)
	sqltest.Require(t, err)
	newEvents, err := s.Events(ctx, primary.ID, 0, 100)
	sqltest.Require(t, err)
	checkTaskMoveEvents(t, oldEvents, once.ID, primary.ID)
	checkTaskMoveEvents(t, newEvents, once.ID, "")

	request(http.MethodPatch, path, `{"archived":false}`, http.StatusOK)
	request(http.MethodPatch, path, `{"archived":true}`, http.StatusOK)
	sqltest.Require(t, s.Tick(ctx, due.Add(time.Minute)))
	sqltest.Require(t, s.Tick(ctx, due.Add(time.Minute+time.Second)))
	history, err := s.TaskRuns(ctx, primary.ID, once.ID, "", 5)
	sqltest.Require(t, err)
	if len(history) != 1 || history[0].ID != previous[0].ID || history[0].DeliveryState != "delivered" {
		t.Fatalf("one-time history changed or delivered twice: %+v", history)
	}
	for _, id := range []string{source.ID, primary.ID} {
		messages, err := s.Messages(ctx, id, 100)
		sqltest.Require(t, err)
		count := 0
		for _, item := range messages {
			if item.Text == once.Text && item.Role == "assistant" {
				count++
			}
		}
		if (id == primary.ID && count != 1) || (id == source.ID && count != 0) {
			t.Fatalf("incorrect delivery count for %s: %d", id, count)
		}
	}
	sqltest.Require(t, s.CancelTask(ctx, primary.ID, interval.ID))
	sqltest.Require(t, s.CancelTask(ctx, primary.ID, paused.ID))
}

func checkTaskMoveEvents(t *testing.T, events []chatdata.Event, id, movedTo string) {
	t.Helper()
	for i := len(events) - 1; i >= 0; i-- {
		if events[i].Type != "task.updated" {
			continue
		}
		var event struct{ TaskID, MovedToSessionID string }
		sqltest.Require(t, json.Unmarshal(events[i].Data, &event))
		if event.TaskID == id {
			if event.MovedToSessionID != movedTo {
				t.Fatalf("move destination %q, want %q", event.MovedToSessionID, movedTo)
			}
			return
		}
	}
	t.Fatal("missing task move event")
}

func TestDeleteSessionCancelsPendingFollowup(t *testing.T) {
	s, ctx := sqltest.Database(t)
	source, err := s.CreateSession(ctx, chatdata.SessionInput{Kind: chatdata.SessionSideChat})
	sqltest.Require(t, err)
	task, err := s.CreateTask(ctx, schedulesdata.Task{SessionID: source.ID, Due: time.Now().Add(time.Hour), Mode: schedulesdata.TaskFollowup, Text: "follow-up from side chat"})
	sqltest.Require(t, err)
	archive := true
	if _, err := s.PrimarySession(ctx); errors.Is(err, recorderr.ErrNotFound) {
		_, err = s.ChangeSession(ctx, source.ID, chatdata.SessionChange{Archived: &archive})
		if !errors.Is(err, chatdata.ErrPrimaryRequiredForTasks) {
			t.Fatalf("missing primary returned %v", err)
		}
	}
	primary := sqltest.TaskMovePrimary(t, s)
	sqltest.Require(t, s.RunTask(ctx, source.ID, task.ID, recorderr.NewID()))
	if _, err := s.ChangeSession(ctx, source.ID, chatdata.SessionChange{Archived: &archive}); !errors.Is(err, chatdata.ErrSessionBusy) {
		t.Fatalf("archive with a queued run returned %v", err)
	}
	runs, err := s.TaskRuns(ctx, source.ID, task.ID, "", 5)
	sqltest.Require(t, err)
	if len(runs) != 1 || runs[0].WorkID == "" {
		t.Fatalf("queued work was not recorded: %+v", runs)
	}
	_, err = s.Pool.ExecContext(ctx, "UPDATE work_items SET priority=10000 WHERE work_id=?1", runs[0].WorkID)
	sqltest.Require(t, err)
	work, err := s.Claim(ctx, "task-move", time.Minute)
	sqltest.Require(t, err)
	if work.ID != runs[0].WorkID {
		t.Fatalf("claimed work %s, want %s", work.ID, runs[0].WorkID)
	}
	sqltest.Require(t, s.FinishResearch(ctx, work, "Move the completed follow-up", "real pending delivery"))
	old, err := s.TaskRuns(ctx, source.ID, task.ID, "", 5)
	sqltest.Require(t, err)
	sqltest.Require(t, s.DeleteSession(ctx, source.ID))
	sqltest.Require(t, s.DeleteSession(ctx, source.ID))
	if len(old) != 1 {
		t.Fatal(old)
	}
	for _, sid := range []string{primary.ID, source.ID} {
		if _, err = s.Task(ctx, sid, task.ID); !errors.Is(err, recorderr.ErrNotFound) {
			t.Fatal(sid, err)
		}
	}
	sqltest.Require(t, s.Tick(ctx, time.Now().Add(time.Second)))
	var stopped bool
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT NOT is_enabled AND i.status='cancelled' AND NOT EXISTS(SELECT 1 FROM deliveries WHERE job_id=? AND status IN ('pending','delivered')) FROM jobs JOIN job_inputs i USING(job_id) WHERE job_id=?`, task.ID, task.ID).Scan(&stopped))
	if !stopped {
		t.Fatal("pending followup survived deletion")
	}
}
