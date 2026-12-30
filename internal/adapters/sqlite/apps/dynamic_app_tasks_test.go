package apps_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	sqlite "github.com/dearsprout/sprout/internal/adapters/sqlite"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	dynamicdata "github.com/dearsprout/sprout/internal/features/apps/dynamic/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/job"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	server "github.com/dearsprout/sprout/internal/transport/http"
)

func waitDynamicTaskFixture(t *testing.T, ctx context.Context, s *sqlite.Store, publication dynamicdata.Publication, task dynamicdata.TaskHandle) dynamicdata.TaskStatus {
	t.Helper()
	for deadline := time.Now().Add(6 * time.Second); ; {
		status, err := s.DynamicAppTaskStatus(ctx, publication.AppID, publication.Version, task.TaskID)
		sqltest.Require(t, err)
		if status.Status == "completed" || status.Status == "failed" {
			return status
		}
		if time.Now().After(deadline) {
			t.Fatalf("task did not settle: %+v", status)
		}
		time.Sleep(25 * time.Millisecond)
	}
}

func TestDynamicAppTaskAuthorizedActionWritesBackWithoutChat(t *testing.T) {
	s, ctx := sqltest.Database(t)
	publication := sqltest.PublishDynamicTaskFixture(t, ctx, s, sqltest.DynamicTaskFixture)
	off := sqltest.DynamicTaskFixture
	off.Capabilities = nil
	unapproved := sqltest.PublishDynamicTaskFixture(t, ctx, s, off)
	if publication.Version == unapproved.Version {
		t.Fatal("task authorization is absent from the publication identity")
	}
	handler := server.New(s, server.Config{})
	route := "/api/v1/apps/" + publication.AppID + "/dynamic"
	bound := route + "/" + publication.Version
	request := func(method, path, input string, code int, result any) {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(input)).WithContext(ctx)
		req.Host = "127.0.0.1"
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != code {
			t.Fatalf("%s %s returned %d, want %d: %s", method, path, rec.Code, code, rec.Body)
		}
		if result != nil {
			sqltest.Require(t, json.Unmarshal(rec.Body.Bytes(), result))
		}
	}
	var descriptor dynamicdata.Publication
	request(http.MethodGet, route, "", 200, &descriptor)
	if descriptor.Version != publication.Version || len(descriptor.Capabilities) != 1 ||
		!reflect.DeepEqual(descriptor.Capabilities, sqltest.DynamicTaskFixture.Capabilities) {
		t.Fatalf("published task scope = %+v", descriptor)
	}
	const start = `{"action":"begin","actionCallId":"start-once","args":{}}`
	unapprovedRoute := "/api/v1/apps/" + unapproved.AppID + "/dynamic"
	request(http.MethodPost, unapprovedRoute+"/"+unapproved.Version+"/actions", start, 403, nil)
	request(http.MethodPost, bound+"/actions", `{"action":"save","actionCallId":"direct-return","args":{"count":999}}`, 403, nil)
	request(http.MethodPost, bound+"/actions", `{"action":"begin","actionCallId":"redirect","args":{"callback":"other"}}`, 403, nil)
	if _, err := s.Submit(ctx, workdata.Submission{SessionID: publication.AppID, Kind: dynamicdata.TaskWorkKind, Text: "unbound"}); !errors.Is(err, recorderr.ErrInvalid) {
		t.Fatalf("unbound work admission = %v", err)
	}
	var accepted, repeated dynamicdata.Reply
	request(http.MethodPost, bound+"/actions", start, 201, &accepted)
	request(http.MethodPost, bound+"/actions", start, 200, &repeated)
	if accepted.Task == nil || repeated.Task == nil || *accepted.Task != *repeated.Task || accepted.Revision != publication.Revision {
		t.Fatalf("task receipt = %+v, replay = %+v", accepted, repeated)
	}
	task := *accepted.Task
	statusPath := "/agent-tasks/" + task.TaskID + "?version=" + publication.Version
	var status dynamicdata.TaskStatus
	request(http.MethodGet, route+statusPath, "", 200, &status)
	if status.TaskHandle != task || status.Status != "queued" || status.ReturnContractStatus != "pending" {
		t.Fatalf("admitted status = %+v", status)
	}
	request(http.MethodGet, unapprovedRoute+statusPath, "", 404, nil)
	request(http.MethodGet, route+"/agent-tasks/"+task.TaskID+"?version="+unapproved.Version, "", 404, nil)
	due := time.Now().UTC().Add(time.Minute).Truncate(time.Microsecond)
	_, _, err := sqltest.SeedDynamicSchedule(ctx, s, publication.AppID, dynamicdata.ScheduleInput{Version: publication.Version, Action: "save", RunAt: &due})
	if !errors.Is(err, dynamicdata.ErrTaskForbidden) {
		t.Fatalf("scheduled callback = %v", err)
	}
	silent, _, err := sqltest.SeedDynamicSchedule(ctx, s, publication.AppID, dynamicdata.ScheduleInput{Version: publication.Version, Action: "begin", RunAt: &due})
	sqltest.Require(t, err)
	sqltest.Require(t, s.TickDynamicAppSchedules(ctx, due))
	runs, err := s.DynamicAppScheduleRuns(ctx, publication.AppID, silent.ID, nil, 10)
	sqltest.Require(t, err)
	if len(runs) != 1 || runs[0].Error != "app_task_forbidden" {
		t.Fatalf("schedule admitted a model task: %+v", runs)
	}
	var admittedCount int
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT count(*) FROM app_tasks WHERE app_id=?1`, publication.AppID).Scan(&admittedCount))
	if admittedCount != 1 {
		t.Fatalf("admitted task count = %d", admittedCount)
	}
	sqltest.Require(t, sqltest.PrioritizeApprovalWork(ctx, s, task.TaskID))
	before, err := s.Events(ctx, publication.AppID, 0, 100)
	sqltest.Require(t, err)
	var calls atomic.Int32
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		calls.Add(1)
		var body struct {
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
			Tools []json.RawMessage `json:"tools"`
		}
		if err := sqltest.DecodeModelFixture(req.Body, &body); err != nil || len(body.Tools) != 0 ||
			len(body.Messages) != 2 || body.Messages[1].Role != "user" || body.Messages[1].Content != "Compute 4 + 6 for this App." {
			t.Errorf("unexpected work model scope: %+v, %v", body, err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		sqltest.WriteDynamicTaskModelResult(w, `{"args":{"count":10}}`)
	}))
	t.Cleanup(model.Close)
	sqltest.StartDynamicTaskWorker(t, ctx, s, model.URL)
	status = waitDynamicTaskFixture(t, ctx, s, publication, task)
	if calls.Load() != 1 || status.Status != "completed" || status.ReturnContractStatus != "satisfied" ||
		status.CompletedAction != "save" || status.Revision == nil || *status.Revision != publication.Revision+1 {
		t.Fatalf("work result = %+v, model calls %d", status, calls.Load())
	}
	request(http.MethodGet, route+statusPath, "", 200, &status)
	var query dynamicdata.Reply
	request(http.MethodPost, bound+"/queries", `{"query":"total"}`, 200, &query)
	if string(query.Data) != `{"count":10}` {
		t.Fatalf("callback result = %+v", query)
	}
	events, err := s.Events(ctx, publication.AppID, before[len(before)-1].Seq, 100)
	sqltest.Require(t, err)
	var updates int
	for _, event := range events {
		if event.Type == "app.updated" {
			updates++
		}
		if strings.HasPrefix(event.Type, "message.") || !strings.Contains(event.Type, ".") {
			t.Fatalf("task emitted a chat event: %+v", event)
		}
	}
	history, err := s.Messages(ctx, publication.AppID, 100)
	sqltest.Require(t, err)
	if updates != 1 || len(history) != 0 {
		t.Fatalf("task updates = %d, history = %+v", updates, history)
	}
}

func TestDynamicAppTaskRecoversCheckpointAfterLeaseExpiry(t *testing.T) {
	s, ctx := sqltest.Database(t)
	publication := sqltest.PublishDynamicTaskFixture(t, ctx, s, sqltest.DynamicTaskFixture)
	task := sqltest.BeginDynamicTaskFixture(t, ctx, s, publication, "restore-once")
	sqltest.Require(t, sqltest.PrioritizeApprovalWork(ctx, s, task.TaskID))
	work, err := s.Claim(ctx, "app-task-first-worker", time.Minute)
	sqltest.Require(t, err)
	if work.ID != task.TaskID {
		t.Fatalf("unexpected claimed work %+v", work)
	}
	checkpoint, err := json.Marshal(map[string]any{
		"version": 1, "system": "Write back the bound task.",
		"messages": []runagent.Item{runagent.Text("user", work.Text)}, "final": `{"args":{"count":12}}`,
	})
	sqltest.Require(t, err)
	sqltest.PinPrompts(t, s, work)
	sqltest.Require(t, sqltest.CommitFixture(s, ctx, work, checkpoint))
	sqltest.Require(t, s.Write(ctx, func(tx *common.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE work_executions SET lease_expires_at=(strftime('%Y-%m-%d %H:%M:%f', 'now', '-1 second') || '000000+00:00') WHERE work_id=?1`, work.ID)
		return err
	}))
	if err := s.CompleteDynamicAppTask(ctx, work, json.RawMessage(`{"count":999}`)); !errors.Is(err, job.ErrLease) {
		t.Fatalf("old worker still owned callback: %v", err)
	}
	var calls atomic.Int32
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusBadRequest)
	}))
	t.Cleanup(model.Close)
	sqltest.StartDynamicTaskWorker(t, ctx, s, model.URL)
	status := waitDynamicTaskFixture(t, ctx, s, publication, task)
	reply, err := s.QueryDynamicApp(ctx, publication.AppID, publication.Version, dynamicdata.Call{Name: "total"})
	sqltest.Require(t, err)
	if calls.Load() != 0 || status.Status != "completed" || status.ReturnContractStatus != "satisfied" ||
		!bytes.Equal(reply.Data, []byte(`{"count":12}`)) || reply.Revision != publication.Revision+1 {
		t.Fatalf("restored work = %+v, reply = %+v, model calls %d", status, reply, calls.Load())
	}
}

func TestDynamicAppTaskPreservesDataOnFailureExpiryAndRepublish(t *testing.T) {
	s, ctx := sqltest.Database(t)
	invalid := sqltest.PublishDynamicTaskFixture(t, ctx, s, sqltest.DynamicTaskFixture)
	bad := sqltest.BeginDynamicTaskFixture(t, ctx, s, invalid, "invalid-result")
	stale := sqltest.PublishDynamicTaskFixture(t, ctx, s, sqltest.DynamicTaskFixture)
	staleTask := sqltest.BeginDynamicTaskFixture(t, ctx, s, stale, "old-published-task")
	source := sqltest.DynamicTaskFixture
	source.Title = "修订应用"
	current, err := sqltest.SeedDynamicPage(ctx, s, stale.AppID, source)
	sqltest.Require(t, err)
	if current.Version == stale.Version {
		t.Fatal("fixture did not replace the publication")
	}
	current, err = sqltest.SeedDynamicPage(ctx, s, stale.AppID, sqltest.DynamicTaskFixture)
	sqltest.Require(t, err)
	if current.Version != stale.Version {
		t.Fatal("fixture did not restore the original content version")
	}
	expired := sqltest.PublishDynamicTaskFixture(t, ctx, s, sqltest.DynamicTaskFixture)
	expiredTask := sqltest.BeginDynamicTaskFixture(t, ctx, s, expired, "expiring-task")
	sqltest.Require(t, s.Write(ctx, func(tx *common.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE app_tasks SET expires_at=(strftime('%Y-%m-%d %H:%M:%f', 'now', '-1 second') || '000000+00:00') WHERE work_id=?1`, expiredTask.TaskID)
		return err
	}))
	for _, task := range []dynamicdata.TaskHandle{bad, staleTask, expiredTask} {
		sqltest.Require(t, sqltest.PrioritizeApprovalWork(ctx, s, task.TaskID))
	}
	var calls atomic.Int32
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		sqltest.WriteDynamicTaskModelResult(w, `{"args":{"count":"unknown"}}`)
	}))
	t.Cleanup(model.Close)
	sqltest.StartDynamicTaskWorker(t, ctx, s, model.URL)
	for _, item := range []struct {
		issued, current dynamicdata.Publication
		task            dynamicdata.TaskHandle
		code            string
	}{
		{invalid, invalid, bad, "app_task_callback_failed"},
		{stale, current, staleTask, "publication_changed"},
		{expired, expired, expiredTask, "app_task_expired"},
	} {
		status := waitDynamicTaskFixture(t, ctx, s, item.issued, item.task)
		reply, err := s.QueryDynamicApp(ctx, item.current.AppID, item.current.Version, dynamicdata.Call{Name: "total"})
		sqltest.Require(t, err)
		history, err := s.Messages(ctx, item.current.AppID, 20)
		sqltest.Require(t, err)
		if status.Status != "failed" || status.ReturnContractStatus != "unsatisfied" || status.FailureReason != item.code ||
			status.Revision != nil || reply.Revision != item.current.Revision || string(reply.Data) != `{"count":0}` || len(history) != 0 {
			t.Fatalf("failed work result = %+v, state = %+v, chat = %+v", status, reply, history)
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("stale or expired task unexpectedly reached model: %d requests", calls.Load())
	}
}
