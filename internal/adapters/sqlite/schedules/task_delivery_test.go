package schedules_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	deliverydata "github.com/dearsprout/sprout/internal/features/delivery/contract"

	inference "github.com/dearsprout/sprout/internal/adapters/model"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	schedulesstore "github.com/dearsprout/sprout/internal/adapters/sqlite/schedules"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	schedulesdata "github.com/dearsprout/sprout/internal/features/schedules/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	server "github.com/dearsprout/sprout/internal/transport/http"
)

func TestTaskDeliveryRequiresRunAndSessionBinding(t *testing.T) {
	s, ctx := sqltest.Database(t)
	owner, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "task owner"})
	sqltest.Require(t, err)
	other, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "separate chat"})
	sqltest.Require(t, err)
	at := time.Now().UTC()
	task, err := s.CreateTask(ctx, schedulesdata.Task{SessionID: owner.ID, Due: at.Add(time.Hour), Text: "Private reminder"})
	sqltest.Require(t, err)
	sqltest.Require(t, s.RunTask(ctx, owner.ID, task.ID, "mismatched-session"))
	_, err = s.Pool.ExecContext(ctx, `UPDATE deliveries SET payload_json=json_set(payload_json,'$.sessionId',?2) WHERE job_id=?1`, task.ID, other.ID)
	sqltest.Require(t, err)
	sqltest.Require(t, s.Write(ctx, func(tx *common.Tx) error {
		return transaction.Enqueue(ctx, tx, "unlinked", task.ID, "unlinked", deliverydata.Delivery{SessionID: owner.ID, Text: task.Text}, "pending", at)
	}))
	sqltest.Require(t, s.Tick(ctx, at.Add(time.Second)))
	var status, reason string
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT status,last_error FROM deliveries WHERE delivery_id='unlinked'`).Scan(&status, &reason))
	if status != "failed" || reason != "delivery has no verified task run" {
		t.Fatalf("unlinked row settled as %q with reason %q", status, reason)
	}
	runs, err := s.TaskRuns(ctx, owner.ID, task.ID, "", 5)
	sqltest.Require(t, err)
	if len(runs) != 1 || runs[0].DeliveryState != "failed" || runs[0].DeliveryReason != "delivery session does not match the task" {
		t.Fatalf("mismatched run history = %+v", runs)
	}
	for _, session := range []chatdata.Session{owner, other} {
		messages, err := s.Messages(ctx, session.ID, 10)
		sqltest.Require(t, err)
		if len(messages) != 0 {
			t.Fatalf("unverified delivery exposed a message in %q: %+v", session.Title, messages)
		}
	}
}

func TestOneTimeReminderKeepsItsSlotAfterManualRun(t *testing.T) {
	s, ctx := sqltest.Database(t)
	session, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "two explicit runs"})
	sqltest.Require(t, err)
	now := time.Now().UTC().Truncate(time.Second)
	sqltest.Require(t, s.SetSettings(ctx, session.ID, workdata.Settings{Followups: false, TimeZone: "UTC",
		QuietFrom: now.Add(-time.Minute).Format("15:04"), QuietTo: now.Add(3 * time.Minute).Format("15:04")}))
	task, err := s.CreateTask(ctx, schedulesdata.Task{SessionID: session.ID, Due: now.Add(time.Minute), Text: "Keep both requests"})
	sqltest.Require(t, err)
	sqltest.Require(t, s.RunTask(ctx, session.ID, task.ID, "earlier-manual-request"))
	sqltest.Require(t, s.Tick(ctx, task.Due))
	runs, err := s.TaskRuns(ctx, session.ID, task.ID, "", 5)
	sqltest.Require(t, err)
	if len(runs) != 2 || runs[0].Trigger != "scheduled" || runs[1].Trigger != "manual" ||
		runs[0].DeliveryState != "pending" || runs[1].DeliveryState != "pending" {
		t.Fatalf("explicit runs lost during quiet hours: %+v", runs)
	}
	sqltest.Require(t, s.Tick(ctx, now.Add(3*time.Minute)))
	sqltest.Require(t, s.Tick(ctx, now.Add(3*time.Minute+time.Second)))
	messages, err := s.Messages(ctx, session.ID, 10)
	sqltest.Require(t, err)
	if len(messages) != 2 || messages[0].Text != task.Text || messages[1].Text != task.Text {
		t.Fatalf("each request should deliver once: %+v", messages)
	}
}

func TestOneTimeReminderLateDeliveryAndExpiry(t *testing.T) {
	for _, tc := range []struct {
		name       string
		delay      time.Duration
		deadline   time.Duration
		queueAtDue bool
		want       string
	}{
		{name: "catch-up after quiet hours", delay: time.Hour, queueAtDue: true, want: "delivered"},
		{name: "queued default deadline", delay: 24 * time.Hour, queueAtDue: true, want: "expired"},
		{name: "default deadline after outage", delay: 24 * time.Hour, want: "expired"},
		{name: "user deadline during quiet hours", delay: 20 * time.Minute, deadline: 20 * time.Minute, queueAtDue: true, want: "expired"},
		{name: "user deadline can extend the default", delay: 25 * time.Hour, deadline: 26 * time.Hour, want: "delivered"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, ctx := sqltest.Database(t)
			session, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "reminder owner"})
			sqltest.Require(t, err)
			at := time.Date(2026, 12, 4, 2, 0, 0, 0, time.UTC)
			quiet := workdata.Settings{Followups: false, QuietFrom: "01:00", QuietTo: "03:00", TimeZone: "UTC"}
			sqltest.Require(t, s.SetSettings(ctx, session.ID, quiet))
			input := schedulesdata.Task{SessionID: session.ID, Due: at, TimeZone: "Asia/Shanghai", Text: "Remember the appointment"}
			if tc.deadline > 0 {
				deadline := at.Add(tc.deadline)
				input.DeliveryDeadline = &deadline
			}
			api := server.New(s, server.Config{})
			raw, err := json.Marshal(server.Task(input))
			sqltest.Require(t, err)
			request := httptest.NewRequest(http.MethodPost, "http://localhost/api/v1/tasks", strings.NewReader(string(raw))).WithContext(ctx)
			request.Header.Set("Content-Type", "application/json")
			response := httptest.NewRecorder()
			api.ServeHTTP(response, request)
			if response.Code != http.StatusCreated {
				t.Fatalf("create task status %d: %s", response.Code, response.Body.String())
			}
			var task server.Task
			sqltest.Require(t, json.Unmarshal(response.Body.Bytes(), &task))
			if !schedulesstore.SameTaskDeadline(input.DeliveryDeadline, task.DeliveryDeadline) {
				t.Fatalf("save deadline = %v, want %v", task.DeliveryDeadline, input.DeliveryDeadline)
			}
			if tc.queueAtDue {
				sqltest.Require(t, s.Tick(ctx, at))
			}
			sqltest.Require(t, s.Tick(ctx, at.Add(tc.delay)))
			sqltest.Require(t, s.Tick(ctx, at.Add(tc.delay+time.Second)))
			response = httptest.NewRecorder()
			api.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "http://localhost/api/v1/tasks/"+task.ID+"/runs?sessionId="+session.ID, nil).WithContext(ctx))
			var history struct{ Runs []schedulesdata.TaskRun }
			if response.Code != http.StatusOK {
				t.Fatalf("run history status %d: %s", response.Code, response.Body.String())
			}
			sqltest.Require(t, json.Unmarshal(response.Body.Bytes(), &history))
			if len(history.Runs) != 1 || history.Runs[0].State != "succeeded" || history.Runs[0].DeliveryState != tc.want || !history.Runs[0].ScheduledFor.Equal(at) {
				t.Fatalf("run history = %+v", history.Runs)
			}
			messages, err := s.Messages(ctx, session.ID, 10)
			sqltest.Require(t, err)
			if tc.want == "delivered" {
				if len(messages) != 1 || messages[0].Text != task.Text+"\n\n⏰ 2026-12-04 10:00 CST" {
					t.Fatalf("expected one reminder with original time: %+v", messages)
				}
				return
			}
			if len(messages) != 0 || history.Runs[0].DeliveryReason != "delivery deadline passed" {
				t.Fatalf("expired delivery lacks a reason or created a message: %+v %+v", history.Runs, messages)
			}
			// An explicit new run remains available after the scheduled occurrence expires.
			sqltest.Require(t, s.SetSettings(ctx, session.ID, workdata.Settings{Followups: false}))
			sqltest.Require(t, s.RunTask(ctx, session.ID, task.ID, "recover"))
			sqltest.Require(t, s.RunTask(ctx, session.ID, task.ID, "recover"))
			sqltest.Require(t, s.Tick(ctx, time.Now().Add(time.Second)))
			messages, err = s.Messages(ctx, session.ID, 10)
			sqltest.Require(t, err)
			if len(messages) != 1 || messages[0].Text != task.Text {
				t.Fatalf("manual run did not deliver exactly once: %+v", messages)
			}
		})
	}
}

func TestScheduledResearchOutcomesWithFollowupsOff(t *testing.T) {
	for _, tc := range []struct {
		name       string
		message    map[string]any
		httpStatus int
		attempt    int
		state      string
		reason     string
		deliver    bool
	}{
		{name: "verified change", message: map[string]any{"content": `{"deliver":true,"text":"The request was approved.","reason":"Verified approval"}`}, state: "succeeded", deliver: true},
		{name: "verified no change", message: map[string]any{"content": `{"deliver":false,"reason":"Verified the state stayed unchanged"}`}, state: "succeeded"},
		{name: "permanent provider failure", httpStatus: http.StatusBadRequest, state: "failed", reason: "HTTP failure"},
		{name: "temporary failure at retry limit", httpStatus: http.StatusInternalServerError, attempt: 6, state: "failed", reason: "model recovery exhausted"},
		{name: "malformed", message: map[string]any{"content": `{oops}`}, state: "failed", reason: "invalid research decision"},
		{name: "missing evidence", message: map[string]any{"content": `{"deliver":false,"reason":"Source did not load","outcome":"unable_to_verify"}`}, state: "failed", reason: "Source did not load"},
		{name: "disallowed tool", message: map[string]any{"tool_calls": []any{map[string]any{
			"id": "call", "type": "function", "function": map[string]string{"name": "cron.create", "arguments": `{}`},
		}}}, state: "failed", reason: "execution budget exceeded"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, ctx := sqltest.Database(t)
			session, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "scheduled check"})
			sqltest.Require(t, err)
			sqltest.Require(t, s.SetSettings(ctx, session.ID, workdata.Settings{Followups: false}))
			task, err := s.CreateTask(ctx, schedulesdata.Task{SessionID: session.ID, Due: time.Now(), Text: "Check approval", Mode: schedulesdata.TaskFollowup})
			sqltest.Require(t, err)
			sqltest.Require(t, s.Tick(ctx, time.Now()))
			if tc.attempt > 0 {
				_, err := s.Pool.ExecContext(ctx, "UPDATE job_runs SET attempt_count=? WHERE job_id=?", tc.attempt, task.ID)
				sqltest.Require(t, err)
			}
			model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				if tc.httpStatus != 0 {
					http.Error(w, "provider error", tc.httpStatus)
					return
				}
				finish := "stop"
				if tc.message["tool_calls"] != nil {
					finish = "tool_calls"
				}
				w.Header().Set("Content-Type", "application/json")
				if err := json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{
					"finish_reason": finish, "message": tc.message,
				}}}); err != nil {
					t.Error(err)
				}
			}))
			defer model.Close()
			runCtx, stop := context.WithCancel(ctx)
			finished := make(chan error, 1)
			runtime := sqltest.NewRuntime(s, inference.Config{Endpoint: model.URL, Model: "fixture"}, nil, nil, nil, nil)
			go func() { finished <- runtime.Run(runCtx) }()
			defer func() { stop(); sqltest.Require(t, <-finished) }()
			for deadline := time.Now().Add(8 * time.Second); ; time.Sleep(20 * time.Millisecond) {
				runs, err := s.TaskRuns(ctx, session.ID, task.ID, "", 5)
				sqltest.Require(t, err)
				if len(runs) == 1 && (runs[0].State == "succeeded" || runs[0].State == "failed") {
					if runs[0].State != tc.state || !strings.Contains(runs[0].ExecutionReason, tc.reason) {
						t.Fatalf("execution history = %+v, want %s %q", runs, tc.state, tc.reason)
					}
					break
				}
				if !time.Now().Before(deadline) {
					t.Fatalf("fixture did not settle: %+v", runs)
				}
			}
			sqltest.Require(t, s.Tick(ctx, time.Now().Add(time.Second)))
			sqltest.Require(t, s.Tick(ctx, time.Now().Add(time.Second)))
			messages, err := s.Messages(ctx, session.ID, 10)
			sqltest.Require(t, err)
			if tc.deliver && (len(messages) != 1 || messages[0].Text != "The request was approved.") || !tc.deliver && len(messages) != 0 {
				t.Fatalf("delivery states did not match the outcome: %+v", messages)
			}
		})
	}
}
