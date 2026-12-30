package apps_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	appsstore "github.com/dearsprout/sprout/internal/adapters/sqlite/apps"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	dynamicdata "github.com/dearsprout/sprout/internal/features/apps/dynamic/contract"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/job"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	server "github.com/dearsprout/sprout/internal/transport/http"
)

func TestDynamicAppScheduleHTTPRunsSilentlyOnce(t *testing.T) {
	s, ctx := sqltest.Database(t)
	primary := sqltest.TaskMovePrimary(t, s)
	history, err := s.Messages(ctx, primary.ID, 1000)
	sqltest.Require(t, err)
	publication := sqltest.PublishDynamicScheduleFixture(t, s, ctx)
	original, err := s.Events(ctx, publication.AppID, 0, 100)
	sqltest.Require(t, err)
	handler := server.New(s, server.Config{})
	route := "/api/v1/apps/" + publication.AppID + "/dynamic/schedules"
	request := func(method, path string, input any, status int, output any) {
		t.Helper()
		var body []byte
		if input != nil {
			var err error
			body, err = json.Marshal(input)
			sqltest.Require(t, err)
		}
		req := httptest.NewRequest(method, path, bytes.NewReader(body)).WithContext(ctx)
		req.Host = "127.0.0.1"
		req.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, req)
		if response.Code != status {
			t.Fatalf("%s %s = %d, want %d. Body %s", method, path, response.Code, status, response.Body)
		}
		if output != nil {
			sqltest.Require(t, json.Unmarshal(response.Body.Bytes(), output))
		}
	}
	var schedules []dynamicdata.Schedule
	request(http.MethodGet, route, nil, http.StatusOK, &schedules)
	if schedules == nil || len(schedules) != 0 {
		t.Fatalf("empty schedules = %#v", schedules)
	}
	due := time.Now().UTC().Add(time.Minute).Truncate(time.Microsecond)
	input := dynamicdata.ScheduleInput{ID: "same_request", Version: publication.Version, Action: "add",
		RunAt: &due, Args: json.RawMessage(`{"amount":2}`)}
	schedule, created, err := sqltest.SeedDynamicSchedule(ctx, s, publication.AppID, input)
	sqltest.Require(t, err)
	if !created || schedule.ID != input.ID || schedule.Status != dynamicdata.ScheduleActive || schedule.NextRunAt == nil || !schedule.NextRunAt.Equal(due) {
		t.Fatalf("created schedule = %+v", schedule)
	}
	input.Args = json.RawMessage(`{ "amount": 2 }`)
	_, created, err = sqltest.SeedDynamicSchedule(ctx, s, publication.AppID, input)
	if err != nil || created {
		t.Fatal(err, created)
	}
	input.Args = json.RawMessage(`{"amount":3}`)
	if _, _, err := sqltest.SeedDynamicSchedule(ctx, s, publication.AppID, input); !errors.Is(err, recorderr.ErrConflict) {
		t.Fatal(err)
	}
	recordRoute := route + "/" + schedule.ID
	request(http.MethodPatch, recordRoute, map[string]bool{"paused": true}, http.StatusOK, &schedule)
	if schedule.Status != dynamicdata.SchedulePaused {
		t.Fatalf("paused schedule = %+v", schedule)
	}
	sqltest.Require(t, s.Tick(ctx, due))
	var page struct {
		Runs []dynamicdata.ScheduleRun `json:"runs"`
		Next string                    `json:"nextCursor"`
	}
	request(http.MethodGet, recordRoute+"/runs", nil, http.StatusOK, &page)
	runs := page.Runs
	if runs == nil || len(runs) != 0 {
		t.Fatalf("paused runs = %#v", runs)
	}
	request(http.MethodPatch, recordRoute, map[string]bool{"paused": false}, http.StatusOK, nil)
	sqltest.Require(t, s.Tick(ctx, due))
	sqltest.Require(t, s.Tick(ctx, due.Add(time.Hour)))
	request(http.MethodGet, recordRoute+"/runs?limit=1", nil, http.StatusOK, &page)
	runs = page.Runs
	if page.Next != "" || len(runs) != 1 || runs[0].Status != "succeeded" || runs[0].Attempts != 1 ||
		runs[0].Revision == nil || *runs[0].Revision != publication.Revision+1 {
		t.Fatalf("finished runs = %+v", runs)
	}
	request(http.MethodGet, recordRoute+"/runs?cursor=invalid", nil, http.StatusBadRequest, nil)
	request(http.MethodGet, route, nil, http.StatusOK, &schedules)
	if len(schedules) != 1 || schedules[0].Status != dynamicdata.ScheduleCompleted || schedules[0].NextRunAt != nil {
		t.Fatalf("completed schedules = %+v", schedules)
	}
	reply, err := s.QueryDynamicApp(ctx, publication.AppID, publication.Version, dynamicdata.Call{Name: "total"})
	sqltest.Require(t, err)
	if string(reply.Data) != `{"count":2}` {
		t.Fatalf("refresh did not update state exactly once: %+v", reply)
	}
	events, err := s.Events(ctx, publication.AppID, original[len(original)-1].Seq, 100)
	sqltest.Require(t, err)
	if len(events) != 1 || events[0].Type != "app.updated" {
		t.Fatalf("refresh events = %+v", events)
	}
	var update dynamicdata.Update
	sqltest.Require(t, json.Unmarshal(events[0].Data, &update))
	if update.Revision != reply.Revision || len(update.InvalidatedQueries) != 1 || update.InvalidatedQueries[0] != "total" {
		t.Fatalf("refresh update = %+v", update)
	}
	after, err := s.Messages(ctx, primary.ID, 1000)
	sqltest.Require(t, err)
	appMessages, err := s.Messages(ctx, publication.AppID, 1000)
	sqltest.Require(t, err)
	if len(after) != len(history) || len(appMessages) != 0 {
		t.Fatal("silent refresh appended a chat message")
	}
	request(http.MethodDelete, recordRoute, nil, http.StatusNoContent, nil)
	request(http.MethodGet, route, nil, http.StatusOK, &schedules)
	request(http.MethodGet, recordRoute+"/runs", nil, http.StatusOK, &page)
	runs = page.Runs
	if len(schedules) != 0 || len(runs) != 1 {
		t.Fatalf("removed schedule and history = %+v, %+v", schedules, runs)
	}
}

func TestDynamicAppScheduleFencesExpiredWorkerAndRecoversReceipt(t *testing.T) {
	s, ctx := sqltest.Database(t)
	publication := sqltest.PublishDynamicScheduleFixture(t, s, ctx)
	due := time.Now().UTC().Add(time.Minute).Truncate(time.Microsecond)
	input := dynamicdata.ScheduleInput{Version: publication.Version, Action: "add", RunAt: &due, Args: json.RawMessage(`{"amount":7}`)}
	schedule, _, err := sqltest.SeedDynamicSchedule(ctx, s, publication.AppID, input)
	sqltest.Require(t, err)
	first, err := s.ClaimDynamicAppSchedule(ctx, due)
	sqltest.Require(t, err)
	if first.Schedule.ID != schedule.ID {
		t.Fatalf("unexpected claim %+v", first)
	}
	call := dynamicdata.Call{ID: first.CallID, Name: schedule.Action, Args: schedule.Args}
	if _, _, err := s.ActOnDynamicApp(ctx, schedule.AppID, schedule.Version, call); !errors.Is(err, recorderr.ErrInvalid) {
		t.Fatalf("unfenced reserved call ID = %v", err)
	}
	expire := func() {
		t.Helper()
		sqltest.Require(t, s.Write(ctx, func(tx *common.Tx) error {
			_, err := tx.ExecContext(ctx, `UPDATE app_schedule_runs SET lease_expires_at=(strftime('%Y-%m-%d %H:%M:%f', 'now', '-1 second') || '000000+00:00')
				WHERE action_id=?1`, call.ID)
			return err
		}))
	}
	expire()
	second, err := s.ClaimDynamicAppSchedule(ctx, due)
	sqltest.Require(t, err)
	if second.CallID != first.CallID || second.Attempt != 2 {
		t.Fatalf("retry is not the same occurrence: %+v", second)
	}
	oldCtx := context.WithValue(ctx, appsstore.DynamicScheduleClaimKey{}, first)
	if _, _, err := s.ActOnDynamicApp(oldCtx, schedule.AppID, schedule.Version, call); !errors.Is(err, job.ErrLease) {
		t.Fatalf("old lease wrote after reclaim: %v", err)
	}
	secondCtx := context.WithValue(ctx, appsstore.DynamicScheduleClaimKey{}, second)
	reply, created, err := s.ActOnDynamicApp(secondCtx, schedule.AppID, schedule.Version, call)
	sqltest.Require(t, err)
	if !created || reply.Revision != publication.Revision+1 {
		t.Fatalf("second worker's action = %+v, created %v", reply, created)
	}
	revised := sqltest.DynamicScheduleFixture
	revised.Title = "发布下一版"
	current, err := sqltest.SeedDynamicPage(ctx, s, schedule.AppID, revised)
	sqltest.Require(t, err)
	expire()
	sqltest.Require(t, s.Tick(ctx, due))
	sqltest.Require(t, s.Tick(ctx, due.Add(time.Hour)))
	runs, err := s.DynamicAppScheduleRuns(ctx, schedule.AppID, schedule.ID, nil, 25)
	sqltest.Require(t, err)
	if len(runs) != 1 || runs[0].Status != "succeeded" || runs[0].Attempts != 3 ||
		runs[0].Revision == nil || *runs[0].Revision != reply.Revision {
		t.Fatalf("recovered runs = %+v", runs)
	}
	schedules, err := s.DynamicAppSchedules(ctx, schedule.AppID)
	sqltest.Require(t, err)
	reply, err = s.QueryDynamicApp(ctx, schedule.AppID, current.Version, dynamicdata.Call{Name: "total"})
	sqltest.Require(t, err)
	if len(schedules) != 1 || schedules[0].Status != dynamicdata.ScheduleStale || string(reply.Data) != `{"count":7}` {
		t.Fatalf("stale schedule and state = %+v, %+v", schedules, reply)
	}
}

func TestDynamicAppScheduleCalendarFailuresAndArchivedApp(t *testing.T) {
	s, ctx := sqltest.Database(t)
	publication := sqltest.PublishDynamicScheduleFixture(t, s, ctx)
	input := dynamicdata.ScheduleInput{Version: publication.Version, Action: "fail", Cron: "0 9 * * *", TimeZone: "Asia/Shanghai"}
	schedule, _, err := sqltest.SeedDynamicSchedule(ctx, s, publication.AppID, input)
	sqltest.Require(t, err)
	due := *schedule.NextRunAt
	if due.UTC().Hour() != 1 {
		t.Fatalf("09:00 Shanghai scheduled for %s", due)
	}
	sqltest.Require(t, s.Tick(ctx, due))
	sqltest.Require(t, s.Tick(ctx, due))
	runs, err := s.DynamicAppScheduleRuns(ctx, publication.AppID, schedule.ID, nil, 25)
	sqltest.Require(t, err)
	if len(runs) != 1 || runs[0].Status != "failed" || runs[0].Error != "app_operation_failed" {
		t.Fatalf("failure history = %+v", runs)
	}
	schedules, err := s.DynamicAppSchedules(ctx, publication.AppID)
	sqltest.Require(t, err)
	if len(schedules) != 1 || schedules[0].NextRunAt == nil || !schedules[0].NextRunAt.Equal(due.Add(24*time.Hour)) {
		t.Fatalf("calendar schedule did not advance: %+v", schedules)
	}
	sqltest.Require(t, s.Write(ctx, func(tx *common.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE sessions SET archived_at=(strftime('%Y-%m-%d %H:%M:%f', 'now') || '000000+00:00') WHERE session_id=?1`, publication.AppID)
		return err
	}))
	sqltest.Require(t, s.Tick(ctx, due.Add(24*time.Hour)))
	if _, err := s.DynamicAppSchedules(ctx, publication.AppID); !errors.Is(err, recorderr.ErrNotFound) {
		t.Fatalf("archived app schedule listing = %v", err)
	}
	var count int
	var recordedError string
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT count(*),min(error_code) FROM app_schedule_runs WHERE app_id=?1`,
		publication.AppID).Scan(&count, &recordedError))
	if count != 1 || strings.Contains(recordedError, "implementation detail") {
		t.Fatalf("archive triggered a run or disclosed error details: %d, %s", count, recordedError)
	}
}

func TestDynamicAppScheduleForWorkRequiresCurrentChatLease(t *testing.T) {
	s, ctx := sqltest.Database(t)
	chat, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "订立刷新计划", Kind: chatdata.SessionSideChat})
	sqltest.Require(t, err)
	submitted, err := s.Submit(ctx, workdata.Submission{SessionID: chat.ID, Text: "每周一早上更新应用"})
	sqltest.Require(t, err)
	sqltest.Require(t, sqltest.PrioritizeApprovalWork(ctx, s, submitted.ID))
	work, err := s.Claim(ctx, "schedule-test", time.Minute)
	sqltest.Require(t, err)
	if work.ID != submitted.ID {
		t.Fatalf("claimed work %s instead of %s", work.ID, submitted.ID)
	}
	defer func() { sqltest.Require(t, s.Finish(ctx, work, "已设置", "")) }()
	publication := sqltest.PublishDynamicScheduleFixture(t, s, ctx)
	input := dynamicdata.ScheduleInput{ID: "scheduler_effect", Version: publication.Version, Action: "add",
		Args: json.RawMessage(`{"amount":1}`), Cron: "0 9 * * 1", TimeZone: "Asia/Shanghai"}
	expired := work
	expired.Generation--
	if _, _, err := s.CreateDynamicAppScheduleForWork(ctx, expired, publication.AppID, input); !errors.Is(err, job.ErrLease) {
		t.Fatalf("old work lease = %v", err)
	}
	mismatched := work
	mismatched.SessionID = publication.AppID
	if _, _, err := s.CreateDynamicAppScheduleForWork(ctx, mismatched, publication.AppID, input); !errors.Is(err, recorderr.ErrNotFound) {
		t.Fatalf("different source session = %v", err)
	}
	schedule, created, err := s.CreateDynamicAppScheduleForWork(ctx, work, publication.AppID, input)
	sqltest.Require(t, err)
	if !created || schedule.ID != input.ID {
		t.Fatalf("created schedule = %+v, created %v", schedule, created)
	}
	defer func() { sqltest.Require(t, s.DeleteDynamicAppSchedule(ctx, publication.AppID, schedule.ID)) }()
	replayed, created, err := s.CreateDynamicAppScheduleForWork(ctx, work, publication.AppID, input)
	sqltest.Require(t, err)
	if created || replayed.ID != schedule.ID || !replayed.NextRunAt.Equal(*schedule.NextRunAt) {
		t.Fatalf("replayed schedule = %+v, created %v", replayed, created)
	}
}

func TestDynamicAppScheduleDeleteStopsInFlightWrite(t *testing.T) {
	s, ctx := sqltest.Database(t)
	publication := sqltest.PublishDynamicScheduleFixture(t, s, ctx)
	due := time.Now().UTC().Add(time.Minute).Truncate(time.Microsecond)
	input := dynamicdata.ScheduleInput{Version: publication.Version, Action: "add", RunAt: &due, Args: json.RawMessage(`{"amount":7}`)}
	schedule, _, err := sqltest.SeedDynamicSchedule(ctx, s, publication.AppID, input)
	sqltest.Require(t, err)
	claim, err := s.ClaimDynamicAppSchedule(ctx, due)
	sqltest.Require(t, err)
	if claim.Schedule.ID != schedule.ID {
		t.Fatalf("unexpected claim %+v", claim)
	}
	sqltest.Require(t, s.DeleteDynamicAppSchedule(ctx, schedule.AppID, schedule.ID))
	sqltest.Require(t, s.RunDynamicAppSchedule(ctx, claim))
	runs, err := s.DynamicAppScheduleRuns(ctx, schedule.AppID, schedule.ID, nil, 25)
	sqltest.Require(t, err)
	reply, err := s.QueryDynamicApp(ctx, publication.AppID, publication.Version, dynamicdata.Call{Name: "total"})
	sqltest.Require(t, err)
	if len(runs) != 1 || runs[0].Status != "failed" || runs[0].Error != "schedule_deleted" ||
		reply.Revision != publication.Revision || string(reply.Data) != `{"count":0}` {
		t.Fatalf("cancelled run = %+v, state = %+v", runs, reply)
	}
}
