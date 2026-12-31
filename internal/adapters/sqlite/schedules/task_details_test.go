package schedules_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	toolspkg "github.com/dearsprout/sprout/internal/bootstrap/tools"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	schedulesdata "github.com/dearsprout/sprout/internal/features/schedules/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	server "github.com/dearsprout/sprout/internal/transport/http"
)

func TestTaskReferenceDetailPauseAndHistory(t *testing.T) {
	s, ctx := sqltest.Database(t)
	session, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "Reading reminders"})
	sqltest.Require(t, err)
	other, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "Other reminders"})
	sqltest.Require(t, err)
	queued, err := s.Submit(ctx, workdata.Submission{SessionID: session.ID, Text: "Remind me in a week to read a story."})
	sqltest.Require(t, err)
	_, err = s.Pool.ExecContext(ctx, "UPDATE work_items SET priority=10000 WHERE work_id=?1", queued.ID)
	sqltest.Require(t, err)
	work, err := s.Claim(ctx, "reading-reminder", time.Minute)
	sqltest.Require(t, err)
	if work.ID != queued.ID {
		t.Fatalf("claimed %s, want %s", work.ID, queued.ID)
	}
	registry := toolspkg.New(s, nil, nil, nil, nil, nil)
	payload := sqltest.Invoke(registry, ctx, work, rttool.Call{ToolCall: llm.ToolCall{Arguments: `{"title":"Reading","summary":"","body":"Read a story","delay_seconds":604800}`, ID: "task-call", Name: "cron.create"}})
	var task schedulesdata.Task
	sqltest.Require(t, json.Unmarshal([]byte(payload), &task))
	if task.Title != "Reading" || task.Text != "Read a story" || task.ID == "" || task.State != "scheduled" || task.SourceMessageID == "" {
		t.Fatalf("created task=%+v from %s", task, payload)
	}
	sqltest.Require(t, s.Finish(ctx, work, "The reading reminder is scheduled.", ""))
	messages, err := s.Messages(ctx, session.ID, 10)
	sqltest.Require(t, err)
	if len(messages) != 3 || messages[0].ID != task.SourceMessageID || len(messages[1].Cards) != 1 ||
		messages[1].Cards[0].Title != "Reading" || messages[1].Cards[0].Kind != "task" || messages[1].Cards[0].ID != task.ID {
		t.Fatalf("task references = %+v", messages)
	}
	events, err := s.Events(ctx, session.ID, 0, 20)
	sqltest.Require(t, err)
	var linked chatdata.Event
	for _, event := range events {
		if sqltest.EventMessage(t, event).ID == messages[1].ID {
			linked = event
		}
	}
	if !strings.Contains(string(linked.Data), `"kind":"task"`) || !strings.Contains(string(linked.Data), task.ID) {
		t.Fatalf("task SSE data = %s", linked.Data)
	}

	api := server.New(s, server.Config{})
	path := "/api/v1/tasks/" + task.ID
	query := "?sessionId=" + session.ID
	request := func(method, path string, code int, out any) {
		t.Helper()
		resp := httptest.NewRecorder()
		api.ServeHTTP(resp, httptest.NewRequest(method, "http://localhost"+path, nil))
		if resp.Code != code {
			t.Fatalf("%s %s = %d %s", method, path, resp.Code, resp.Body)
		}
		if out != nil {
			sqltest.Require(t, json.Unmarshal(resp.Body.Bytes(), out))
		}
	}
	var history struct {
		Runs       []schedulesdata.TaskRun `json:"runs"`
		NextCursor string                  `json:"nextCursor"`
	}
	request(http.MethodGet, path+"/runs"+query, 200, &history)
	if len(history.Runs) != 0 {
		t.Fatalf("new task had synthetic run history: %+v", history.Runs)
	}
	request(http.MethodGet, path+"/runs?sessionId="+other.ID, 404, nil)
	request(http.MethodPost, path+"/pause?sessionId="+other.ID, 404, nil)
	var changed server.Task
	request(http.MethodPost, path+"/pause"+query, 200, &changed)
	if changed.State != "paused" {
		t.Fatalf("paused task = %+v", changed)
	}
	request(http.MethodPost, path+"/pause"+query, 200, nil)
	sqltest.Require(t, s.Tick(ctx, task.Due.Add(time.Millisecond)))
	request(http.MethodGet, path+"/runs"+query, 200, &history)
	if len(history.Runs) != 0 {
		t.Fatalf("paused schedule started a run: %+v", history.Runs)
	}
	request(http.MethodPost, path+"/resume"+query, 200, &changed)
	if changed.State != "scheduled" || !changed.Due.Equal(task.Due) {
		t.Fatalf("resumed task = %+v", changed)
	}
	sqltest.Require(t, s.RunTask(ctx, session.ID, task.ID, "manual-history-"+session.ID))
	sqltest.Require(t, s.Tick(ctx, task.Due.Add(time.Millisecond)))
	request(http.MethodGet, path+"/runs"+query+"&limit=1", 200, &history)
	if len(history.Runs) != 1 || history.NextCursor == "" || history.Runs[0].Trigger != "scheduled" ||
		history.Runs[0].State != "succeeded" {
		t.Fatalf("first run page = %+v", history)
	}
	before := history.NextCursor
	history.NextCursor = ""
	request(http.MethodGet, path+"/runs"+query+"&cursor="+url.QueryEscape(before), 200, &history)
	if len(history.Runs) != 1 || history.Runs[0].Trigger != "manual" || history.NextCursor != "" {
		t.Fatalf("second run page = %+v", history)
	}
	request(http.MethodPost, path+"/pause"+query, 409, nil)
	events, err = s.Events(ctx, session.ID, 0, 100)
	sqltest.Require(t, err)
	var states []string
	for _, event := range events {
		if event.Type == "task.updated" {
			var update struct{ State string }
			sqltest.Require(t, json.Unmarshal(event.Data, &update))
			states = append(states, update.State)
		}
	}
	// Both the manual and scheduled runs are pending when Tick starts. The
	// first delivery therefore leaves the other pending; only the second can
	// project the task as delivered.
	if !slices.Equal(states, []string{"scheduled", "paused", "scheduled", "scheduled", "pending_delivery", "pending_delivery", "delivered"}) {
		t.Fatalf("reminder changes: %v", states)
	}
	rows, err := s.Pool.QueryContext(ctx, `SELECT d.delivery_id,d.source_run_id,r.trigger_kind,d.status,d.attempt_count
        FROM deliveries d JOIN job_runs r ON r.job_run_id=d.source_run_id
        WHERE d.job_id=?1 ORDER BY r.trigger_kind`, task.ID)
	sqltest.Require(t, err)
	type receipt struct {
		key, run, trigger, status string
		attempts                  int
	}
	receipts, err := common.CollectRows(rows, func(row common.Scanner) (receipt, error) {
		var v receipt
		err := row.Scan(&v.key, &v.run, &v.trigger, &v.status, &v.attempts)
		return v, err
	})
	sqltest.Require(t, err)
	if len(receipts) != 2 || receipts[0].trigger != "manual" || receipts[1].trigger != "scheduled" || receipts[0].key == receipts[1].key {
		t.Fatalf("independent task deliveries: %+v", receipts)
	}
	for _, receipt := range receipts {
		if receipt.key != receipt.run || receipt.status != "delivered" || receipt.attempts != 1 {
			t.Fatalf("delivery receipt: %+v", receipt)
		}
	}
	delivered, err := s.Messages(ctx, session.ID, 10)
	sqltest.Require(t, err)
	if len(delivered) != 5 || delivered[3].ID == delivered[4].ID || delivered[3].Text != task.Text || delivered[4].Text != task.Text {
		t.Fatalf("each distinct run must deliver exactly one message: %+v", delivered)
	}
	after := events[len(events)-1].Seq
	sqltest.Require(t, s.RunTask(ctx, session.ID, task.ID, "manual-history-"+session.ID))
	sqltest.Require(t, s.Tick(ctx, task.Due.Add(2*time.Millisecond)))
	replayEvents, err := s.Events(ctx, session.ID, after, 100)
	sqltest.Require(t, err)
	replayMessages, err := s.Messages(ctx, session.ID, 10)
	sqltest.Require(t, err)
	if len(replayEvents) != 0 || len(replayMessages) != len(delivered) {
		t.Fatalf("idempotent replay emitted events=%+v messages=%+v", replayEvents, replayMessages)
	}
}

func TestTaskChangesReachSessionStream(t *testing.T) {
	s, ctx := sqltest.Database(t)
	session, err := s.CreateSession(ctx, chatdata.SessionInput{Kind: chatdata.SessionSideChat})
	sqltest.Require(t, err)
	var after int64
	check := func(taskID, taskState, runState string) {
		t.Helper()
		events, err := s.Events(ctx, session.ID, after, 100)
		sqltest.Require(t, err)
		var projected []string
		for _, event := range events {
			after = event.Seq
			if event.Type != "task.updated" {
				continue
			}
			var update struct{ TaskID, State, RunState string }
			sqltest.Require(t, json.Unmarshal(event.Data, &update))
			if update.TaskID != taskID {
				t.Fatalf("other task in scoped updates: %+v", update)
			}
			projected = append(projected, update.State+"/"+update.RunState)
		}
		if taskState == "" && len(projected) == 0 {
			return
		}
		if len(projected) != 1 || projected[0] != taskState+"/"+runState {
			t.Fatalf("task %s updates %v, want %s/%s", taskID, projected, taskState, runState)
		}
	}
	due := time.Now().UTC().Add(time.Hour)
	task, err := s.CreateTask(ctx, schedulesdata.Task{SessionID: session.ID, Text: "Read a story", Mode: schedulesdata.TaskFollowup, Due: due})
	sqltest.Require(t, err)
	check(task.ID, "scheduled", "")
	_, err = s.CreateTask(ctx, task)
	sqltest.Require(t, err)
	check(task.ID, "", "")
	task.Text = "Read a new story"
	_, err = s.UpdateTask(ctx, task)
	sqltest.Require(t, err)
	check(task.ID, "scheduled", "")
	key := recorderr.NewID()
	sqltest.Require(t, s.RunTask(ctx, session.ID, task.ID, key))
	check(task.ID, "scheduled", "queued")
	sqltest.Require(t, s.RunTask(ctx, session.ID, task.ID, key))
	check(task.ID, "", "")
	runs, err := s.TaskRuns(ctx, session.ID, task.ID, "", 1)
	sqltest.Require(t, err)
	if len(runs) != 1 || runs[0].WorkID == "" {
		t.Fatalf("queued run: %+v", runs)
	}
	_, err = s.Pool.ExecContext(ctx, "UPDATE work_items SET priority=10000 WHERE work_id=?1", runs[0].WorkID)
	sqltest.Require(t, err)
	work, err := s.Claim(ctx, "task-changes", time.Minute)
	sqltest.Require(t, err)
	if work.ID != runs[0].WorkID {
		t.Fatalf("claimed %s, want %s", work.ID, runs[0].WorkID)
	}
	check(task.ID, "scheduled", "running")
	sqltest.Require(t, s.FinishResearch(ctx, work, "One new story", "Reading update"))
	check(task.ID, "scheduled", "pending_delivery")
	sqltest.Require(t, s.Tick(ctx, time.Now().UTC().Add(time.Second)))
	check(task.ID, "scheduled", "delivered")
	sqltest.Require(t, s.CancelTask(ctx, session.ID, task.ID))
	check(task.ID, "cancelled", "")
	sqltest.Require(t, s.CancelTask(ctx, session.ID, task.ID))
	check(task.ID, "", "")

	api := server.New(s, server.Config{})
	archived := true
	_, err = s.ChangeSession(ctx, session.ID, chatdata.SessionChange{Archived: &archived})
	sqltest.Require(t, err)
	for _, remove := range []bool{false, true} {
		if remove {
			sqltest.Require(t, s.DeleteSession(ctx, session.ID))
		}
		for _, path := range []string{"/api/v1/tasks", "/api/v1/hooks/events"} {
			body := fmt.Sprintf(`{"sessionId":%q,"id":%q,"text":"Late request"`, session.ID, recorderr.NewID())
			if path == "/api/v1/tasks" {
				body += fmt.Sprintf(` ,"dueAt":%q`, due.Format(time.RFC3339))
			}
			request := httptest.NewRequestWithContext(ctx, http.MethodPost, "http://localhost"+path, strings.NewReader(body+"}"))
			request.Header.Set("Content-Type", "application/json")
			response := httptest.NewRecorder()
			api.ServeHTTP(response, request)
			if response.Code != http.StatusNotFound {
				t.Fatalf("archived/deleted session %s = %d %s", path, response.Code, response.Body)
			}
		}
	}
}
