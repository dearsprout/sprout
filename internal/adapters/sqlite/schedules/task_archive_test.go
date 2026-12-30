package schedules_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"testing"
	"time"

	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	schedulesdata "github.com/dearsprout/sprout/internal/features/schedules/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/job"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	server "github.com/dearsprout/sprout/internal/transport/http"
)

func TestTaskArchiveKeepsHistoryAndStopsDelivery(t *testing.T) {
	s, ctx := sqltest.Database(t)
	session, err := s.CreateSession(ctx, chatdata.SessionInput{Kind: chatdata.SessionSideChat})
	sqltest.Require(t, err)
	other, err := s.CreateSession(ctx, chatdata.SessionInput{Kind: chatdata.SessionSideChat})
	sqltest.Require(t, err)
	due := time.Now().UTC().Add(time.Hour)
	task, err := s.CreateTask(ctx, schedulesdata.Task{SessionID: session.ID, Text: "Read a story",
		Due: due, Mode: schedulesdata.TaskFollowup, Interval: 300})
	sqltest.Require(t, err)
	otherTask, err := s.CreateTask(ctx, schedulesdata.Task{SessionID: other.ID, Text: task.Text, Due: due.Add(24 * time.Hour)})
	sqltest.Require(t, err)
	legacy, err := s.CreateTask(ctx, schedulesdata.Task{SessionID: session.ID, Text: "Legacy cancellation", Due: due})
	sqltest.Require(t, err)
	systemID := recorderr.NewID()
	_, err = s.Pool.ExecContext(ctx, `INSERT INTO jobs(job_id,schedule_kind,schedule_expression)
		VALUES(?1,'once','')`, systemID)
	sqltest.Require(t, err)

	api := server.New(s, server.Config{})
	request := func(method, path string, status int, out any) {
		t.Helper()
		reply := sqltest.ReadingRequest(ctx, api, method, path, "")
		if reply.Code != status {
			t.Fatalf("%s %s = %d %s, want %d", method, path, reply.Code, reply.Body, status)
		}
		if status == http.StatusNoContent && reply.Body.Len() != 0 {
			t.Fatalf("DELETE returned a nonempty 204 body: %q", reply.Body)
		}
		if out != nil {
			sqltest.Require(t, json.Unmarshal(reply.Body.Bytes(), out))
		}
	}
	var capabilities struct{ TaskArchiveActions bool }
	request(http.MethodGet, "/api/v1/sessions/capabilities", 200, &capabilities)
	if !capabilities.TaskArchiveActions {
		t.Fatal("task archive capability is absent")
	}
	base := "/api/v1/tasks/"
	query := "?sessionId=" + session.ID
	otherQuery := "?sessionId=" + other.ID
	path := base + task.ID
	request(http.MethodDelete, path+otherQuery, 404, nil)
	request(http.MethodDelete, base+otherTask.ID+query, 404, nil)
	request(http.MethodDelete, base+systemID+query, 404, nil)
	request(http.MethodPost, base+legacy.ID+"/cancel"+query, 200, nil)

	runs := func() map[string]schedulesdata.TaskRun {
		t.Helper()
		var history struct{ Runs []schedulesdata.TaskRun }
		request(http.MethodGet, path+"/runs"+query, 200, &history)
		index := make(map[string]schedulesdata.TaskRun, len(history.Runs))
		for _, run := range history.Runs {
			index[run.ID] = run
		}
		return index
	}
	queue := func(claim bool) (string, workdata.Work) {
		t.Helper()
		key := recorderr.NewID()
		sqltest.Require(t, s.RunTask(ctx, session.ID, task.ID, key))
		id := "manual:" + task.ID + ":" + key
		run := runs()[id]
		if run.State != "queued" || run.WorkID == "" {
			t.Fatalf("missing queued run: %+v", run)
		}
		if !claim {
			return id, workdata.Work{}
		}
		_, err := s.Pool.ExecContext(ctx, "UPDATE work_items SET priority=10000 WHERE work_id=?1", run.WorkID)
		sqltest.Require(t, err)
		work, err := s.Claim(ctx, "task-archive", time.Minute)
		sqltest.Require(t, err)
		if work.ID != run.WorkID {
			t.Fatalf("claimed %s, want %s", work.ID, run.WorkID)
		}
		return id, work
	}
	deliveredID, delivered := queue(true)
	sqltest.Require(t, s.FinishResearch(ctx, delivered, "已送达的内容", "已完成"))
	sqltest.Require(t, s.Tick(ctx, time.Now().UTC().Add(time.Second)))
	pendingID, pending := queue(true)
	sqltest.Require(t, s.FinishResearch(ctx, pending, "不应在归档后送达的内容", "已完成"))
	runningID, running := queue(true)
	queuedID, _ := queue(false)
	previous := runs()
	if len(previous) != 4 || previous[deliveredID].DeliveryState != "delivered" ||
		previous[pendingID].State != "succeeded" || previous[pendingID].DeliveryState != "pending" ||
		previous[runningID].State != "running" || previous[queuedID].State != "queued" {
		t.Fatalf("fixture history: %+v", previous)
	}
	before, err := s.Events(ctx, session.ID, 0, 100)
	sqltest.Require(t, err)
	cursor := before[len(before)-1].Seq

	request(http.MethodDelete, path+query, 204, nil)
	var archived schedulesdata.Task
	request(http.MethodGet, path+query, 200, &archived)
	if archived.ID != task.ID || archived.SessionID != session.ID || archived.ArchivedAt == nil || archived.State != "cancelled" {
		t.Fatalf("historical detail: %+v", archived)
	}
	request(http.MethodDelete, path+query, 204, nil)
	request(http.MethodDelete, path+otherQuery, 404, nil)
	request(http.MethodGet, path+otherQuery, 404, nil)
	request(http.MethodGet, path+"/runs"+otherQuery, 404, nil)
	request(http.MethodPost, path+"/pause"+query, 409, nil)
	request(http.MethodPost, path+"/resume"+query, 409, nil)
	request(http.MethodPost, path+"/cancel"+query, 200, nil)
	if err := s.RunTask(ctx, session.ID, task.ID, recorderr.NewID()); !errors.Is(err, recorderr.ErrConflict) {
		t.Fatalf("manual run of archived task: %v", err)
	}
	if err := s.FinishResearch(ctx, running, "迟到的内容", "已完成"); !errors.Is(err, job.ErrLease) {
		t.Fatalf("late worker after archive: %v", err)
	}
	sqltest.Require(t, s.Tick(ctx, due.Add(time.Second)))

	var readback schedulesdata.Task
	request(http.MethodGet, path+query, 200, &readback)
	if readback.ArchivedAt == nil || !readback.ArchivedAt.Equal(*archived.ArchivedAt) {
		t.Fatalf("archive timestamp changed on replay: %v → %v", archived.ArchivedAt, readback.ArchivedAt)
	}
	var directory []schedulesdata.Task
	request(http.MethodGet, "/api/v1/tasks"+query, 200, &directory)
	if len(directory) != 1 || directory[0].ID != legacy.ID || directory[0].State != "cancelled" || directory[0].ArchivedAt != nil {
		t.Fatalf("ordinary directory after archive: %+v", directory)
	}
	request(http.MethodGet, "/api/v1/tasks"+otherQuery, 200, &directory)
	if len(directory) != 1 || directory[0].ID != otherTask.ID || directory[0].State != "scheduled" {
		t.Fatalf("other directory after archive: %+v", directory)
	}
	var disabled, systemEnabled bool
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT
		(SELECT NOT is_enabled FROM jobs WHERE job_id=?1),
		(SELECT is_enabled FROM jobs WHERE job_id=?2)`, task.ID, systemID).Scan(&disabled, &systemEnabled))
	if !disabled || !systemEnabled {
		t.Fatalf("scheduler flags: own disabled=%v system enabled=%v", disabled, systemEnabled)
	}
	current := runs()
	wantPending := previous[pendingID]
	wantPending.DeliveryState = "cancelled"
	if len(current) != len(previous) || !reflect.DeepEqual(current[deliveredID], previous[deliveredID]) ||
		!reflect.DeepEqual(current[pendingID], wantPending) ||
		current[runningID].State != "cancelled" || current[queuedID].State != "cancelled" {
		t.Fatalf("historical runs: before=%+v after=%+v", previous, current)
	}
	events, err := s.Events(ctx, session.ID, cursor, 100)
	sqltest.Require(t, err)
	count := 0
	for _, event := range events {
		if event.Type != "task.updated" {
			continue
		}
		count++
		var update struct {
			TaskID     string
			State      string
			ArchivedAt *time.Time
		}
		sqltest.Require(t, json.Unmarshal(event.Data, &update))
		if update.TaskID != task.ID || update.State != "cancelled" ||
			update.ArchivedAt == nil || !update.ArchivedAt.Equal(*archived.ArchivedAt) {
			t.Fatalf("archive event: %s", event.Data)
		}
	}
	if count != 1 {
		t.Fatalf("task updates through archive and replay: %d", count)
	}
}
