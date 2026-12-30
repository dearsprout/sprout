package apps_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	appsstore "github.com/dearsprout/sprout/internal/adapters/sqlite/apps"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	toolspkg "github.com/dearsprout/sprout/internal/bootstrap/tools"
	dynamicdata "github.com/dearsprout/sprout/internal/features/apps/dynamic/contract"
	appstools "github.com/dearsprout/sprout/internal/features/apps/tools"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
	server "github.com/dearsprout/sprout/internal/transport/http"
)

func TestDynamicAppScheduleFiniteHTTPCountsActualSlots(t *testing.T) {
	store, ctx := sqltest.Database(t)
	main, err := store.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	history, err := store.Messages(ctx, main.ID, 100)
	sqltest.Require(t, err)
	source := sqltest.DynamicScheduleFixture
	source.Program = `return {queries:{total:({state})=>({count:state.count})}, actions:{
		add: ({state})=>{
			if (state.blocked) throw Error("fixture action failure");
			return {state:{...state,count:state.count+1},data:null};
		},
		block: ({state},{blocked})=>({state:{...state,blocked},data:null})
	}};`
	publication := sqltest.PublishDynamicTaskFixture(t, ctx, store, source)
	mainHistorySize := len(history)
	api := server.New(store, server.Config{})
	route := "/api/v1/apps/" + publication.AppID + "/dynamic/schedules"
	record := route + "/finite_refresh"
	maxRuns := int64(3)
	input := dynamicdata.ScheduleInput{ID: "finite_refresh", Version: publication.Version, Action: "add", Cron: "*/5 * * * *", TimeZone: "UTC", MaxRuns: &maxRuns}
	schedule, created, err := sqltest.SeedDynamicSchedule(ctx, store, publication.AppID, input)
	sqltest.Require(t, err)
	if !created {
		t.Fatal("missing schedule")
	}
	if schedule.ScheduledRuns != 0 || schedule.MaxRuns == nil || *schedule.MaxRuns != 3 || schedule.NextRunAt == nil {
		t.Fatalf("created finite refresh = %+v", schedule)
	}
	due := *schedule.NextRunAt
	maxRuns = 2
	if _, _, err := sqltest.SeedDynamicSchedule(ctx, store, publication.AppID, input); err == nil {
		t.Fatal("changed limit accepted")
	}
	maxRuns = 3
	read := func() dynamicdata.Schedule {
		t.Helper()
		response := sqltest.ReadingRequest(ctx, api, http.MethodGet, route, "")
		var schedules []dynamicdata.Schedule
		if response.Code != http.StatusOK {
			t.Fatalf("list status = %d: %s", response.Code, response.Body)
		}
		sqltest.Require(t, json.Unmarshal(response.Body.Bytes(), &schedules))
		if len(schedules) != 1 || schedules[0].ID != schedule.ID || schedules[0].MaxRuns == nil || *schedules[0].MaxRuns != 3 {
			t.Fatalf("list = %+v", schedules)
		}
		return schedules[0]
	}
	block := func(id, args string) {
		t.Helper()
		_, _, err := store.ActOnDynamicApp(ctx, publication.AppID, publication.Version,
			dynamicdata.Call{ID: id, Name: "block", Args: json.RawMessage(args)})
		sqltest.Require(t, err)
	}
	sqltest.Require(t, store.TickDynamicAppSchedules(ctx, due.Add(-time.Second)))
	if current := read(); current.ScheduledRuns != 0 {
		t.Fatalf("ran early: %+v", current)
	}
	sqltest.Require(t, store.TickDynamicAppSchedules(ctx, due))
	sqltest.Require(t, store.TickDynamicAppSchedules(ctx, due))
	if replay, created, err := sqltest.SeedDynamicSchedule(ctx, store, publication.AppID, input); err != nil || created || replay.ScheduledRuns != 1 || replay.NextRunAt == nil || !replay.NextRunAt.Equal(due.Add(5*time.Minute)) {
		t.Fatalf("live repeat receipt = %+v", replay)
	}
	block("fixture_block", `{"blocked":true}`)
	late := due.Add(31 * time.Minute)
	sqltest.Require(t, store.TickDynamicAppSchedules(ctx, late))
	second := read()
	if second.ScheduledRuns != 2 || second.NextRunAt == nil || !second.NextRunAt.Equal(due.Add(35*time.Minute)) {
		t.Fatalf("missed slots consumed extra runs or made a catch-up burst: %+v", second)
	}
	block("fixture_unblock", `{"blocked":false}`)
	last, err := store.ClaimDynamicAppSchedule(ctx, *second.NextRunAt)
	sqltest.Require(t, err)
	if last.Schedule.AppID != publication.AppID || last.Schedule.ScheduledRuns != 3 || last.Attempt != 1 {
		t.Fatalf("last admitted slot = %+v", last)
	}
	if current := read(); current.ScheduledRuns != 3 || current.NextRunAt != nil || current.Status != dynamicdata.ScheduleActive {
		t.Fatalf("final pending slot projected another due time: %+v", current)
	}
	for _, change := range []struct{ body, status string }{{`{"paused":true}`, dynamicdata.SchedulePaused}, {`{"paused":false}`, dynamicdata.ScheduleActive}} {
		response := sqltest.ReadingRequest(ctx, api, http.MethodPatch, record, change.body)
		var current dynamicdata.Schedule
		if response.Code != http.StatusOK {
			t.Fatalf("pause/resume status = %d: %s", response.Code, response.Body)
		}
		sqltest.Require(t, json.Unmarshal(response.Body.Bytes(), &current))
		if current.ScheduledRuns != 3 || current.NextRunAt != nil || current.Status != change.status {
			t.Fatalf("pause/resume gave another due time: %+v", current)
		}
	}
	claimed := context.WithValue(ctx, appsstore.DynamicScheduleClaimKey{}, last)
	_, created, err = store.ActOnDynamicApp(claimed, publication.AppID, publication.Version,
		dynamicdata.Call{ID: last.CallID, Name: "add", Args: schedule.Args})
	sqltest.Require(t, err)
	if !created {
		t.Fatal("the last worker did not publish its action receipt")
	}
	_, err = store.Pool.ExecContext(ctx, `UPDATE app_schedule_runs
		SET lease_expires_at=(strftime('%Y-%m-%d %H:%M:%f', 'now', '-1 second') || '000000+00:00') WHERE action_id=?1`, last.CallID)
	sqltest.Require(t, err)
	resumed, err := store.ClaimDynamicAppSchedule(ctx, due.Add(time.Hour))
	sqltest.Require(t, err)
	if resumed.CallID != last.CallID || !resumed.ScheduledFor.Equal(last.ScheduledFor) || resumed.Attempt != 2 || resumed.Schedule.ScheduledRuns != 3 {
		t.Fatalf("reclaimed the wrong slot or counted it twice: %+v", resumed)
	}
	sqltest.Require(t, store.RunDynamicAppSchedule(ctx, resumed))
	for range 2 {
		sqltest.Require(t, store.TickDynamicAppSchedules(ctx, due.Add(time.Hour)))
	}
	if current := read(); current.ScheduledRuns != 3 || current.NextRunAt != nil || current.Status != dynamicdata.ScheduleCompleted {
		t.Fatalf("did not stop at the third slot: %+v", current)
	}
	response := sqltest.ReadingRequest(ctx, api, http.MethodPatch, record, `{"paused":false}`)
	if response.Code != http.StatusConflict {
		t.Fatalf("completed limit could be resumed: %d %s", response.Code, response.Body)
	}
	runs, err := store.DynamicAppScheduleRuns(ctx, publication.AppID, schedule.ID, nil, 10)
	sqltest.Require(t, err)
	if len(runs) != 3 || runs[0].Status != "succeeded" || runs[0].Attempts != 2 || runs[1].Status != "failed" ||
		runs[1].Error != "app_operation_failed" || !runs[1].ScheduledFor.Equal(due.Add(5*time.Minute)) || runs[2].Status != "succeeded" {
		t.Fatalf("run slots or retry history = %+v", runs)
	}
	stateReply, err := store.QueryDynamicApp(ctx, publication.AppID, publication.Version, dynamicdata.Call{Name: "total"})
	sqltest.Require(t, err)
	if string(stateReply.Data) != `{"count":2}` {
		t.Fatalf("two successes should have changed state exactly twice: %+v", stateReply)
	}
	history, err = store.Messages(ctx, main.ID, 100)
	sqltest.Require(t, err)
	roomHistory, err := store.Messages(ctx, publication.AppID, 100)
	sqltest.Require(t, err)
	if len(history) != mainHistorySize || len(roomHistory) != 0 {
		t.Fatal("a finite silent refresh wrote a chat message")
	}
}

func TestDynamicAppScheduleFiniteTool(t *testing.T) {
	store, ctx := sqltest.Database(t)
	publication := sqltest.PublishDynamicScheduleFixture(t, store, ctx)
	side, err := store.CreateSession(ctx, chatdata.SessionInput{Kind: chatdata.SessionSideChat, Title: "静默刷新安排"})
	sqltest.Require(t, err)
	submitted, err := store.Submit(ctx, workdata.Submission{SessionID: side.ID, Text: "每五分钟刷新应用，只运行三次。"})
	sqltest.Require(t, err)
	sqltest.Require(t, sqltest.PrioritizeApprovalWork(ctx, store, submitted.ID))
	work, err := store.Claim(ctx, "finite-app-tool", time.Minute)
	sqltest.Require(t, err)
	if work.ID != submitted.ID {
		t.Fatalf("claimed %s instead of %s", work.ID, submitted.ID)
	}
	defer func() { sqltest.Require(t, store.Finish(ctx, work, "已安排静默刷新。", "")) }()
	registry := toolspkg.New(store, nil, nil, nil, nil, nil)
	invoke := func(id, timing string) string {
		t.Helper()
		return sqltest.Invoke(registry, ctx, work, rttool.Call{ToolCall: llm.ToolCall{Arguments: `{"app_id":"` + publication.AppID + `","version":"` + publication.Version + `","action":"add",` + timing + `}`, ID: id, Name: appstools.ScheduleDynamicAppRefresh}})
	}
	for _, timing := range []string{`"at":"2027-01-01T09:00:00+08:00","max_runs":1`, `"expression":"*/5 * * * *","zone":"UTC","max_runs":0`} {
		var result struct{ Error string }
		sqltest.Require(t, json.Unmarshal([]byte(invoke("invalid", timing)), &result))
		if result.Error == "" {
			t.Fatalf("tool accepted invalid timing: %s", timing)
		}
	}
	var schedule dynamicdata.Schedule
	sqltest.Require(t, json.Unmarshal([]byte(invoke("three", `"expression":"*/5 * * * *","zone":"UTC","max_runs":3`)), &schedule))
	if schedule.MaxRuns == nil || *schedule.MaxRuns != 3 || schedule.ScheduledRuns != 0 || schedule.AppID != publication.AppID {
		t.Fatalf("finite tool result = %+v", schedule)
	}
	sqltest.Require(t, store.DeleteDynamicAppSchedule(ctx, publication.AppID, schedule.ID))
}

func TestDynamicAppScheduleFinitePublicSourceFailureStops(t *testing.T) {
	store, ctx := sqltest.Database(t)
	const topic = "NASA 公开的科学观测资料"
	source := dynamicdata.Source{Title: "公开资料计划", HTML: `<!doctype html><head></head><body>公开资料</body>`,
		Program:      `return {queries:{latest:({state})=>state},actions:{refresh:async({tool})=>({state:{status:(await tool.search("` + topic + `")).status}})}};`,
		Capabilities: []dynamicdata.Capability{{Action: "refresh", Uses: []string{"search"}}},
	}
	app := sqltest.PublishDynamicTaskFixture(t, ctx, store, source)
	limit := int64(1)
	schedule, _, err := sqltest.SeedDynamicSchedule(ctx, store, app.AppID, dynamicdata.ScheduleInput{
		Version: app.Version, Action: "refresh", Cron: "*/5 * * * *", MaxRuns: &limit,
	})
	sqltest.Require(t, err)
	if schedule.NextRunAt == nil {
		t.Fatal("no first slot for the public schedule")
	}
	due := *schedule.NextRunAt
	calls := 0
	store.BindCapabilities = func(context.Context) dynamicdata.Host {
		return func(_ context.Context, _, _ string, r dynamicdata.Request) (json.RawMessage, error) {
			query := r.Value
			calls++
			if query != topic {
				t.Errorf("public query = %q", query)
			}
			return json.RawMessage(`{"status":"failed","code":"timeout","reason":"请求超时"}`), nil
		}
	}
	sqltest.Require(t, store.TickDynamicAppSchedules(ctx, due))
	sqltest.Require(t, store.TickDynamicCapabilities(ctx, due))
	sqltest.Require(t, store.TickDynamicCapabilities(ctx, due.Add(time.Hour)))
	schedules, err := store.DynamicAppSchedules(ctx, app.AppID)
	sqltest.Require(t, err)
	runs, err := store.DynamicAppScheduleRuns(ctx, app.AppID, schedule.ID, nil, 10)
	sqltest.Require(t, err)
	if calls != 1 || len(schedules) != 1 || schedules[0].Status != dynamicdata.ScheduleCompleted || schedules[0].ScheduledRuns != 1 ||
		len(runs) != 1 || runs[0].Status != "failed" || runs[0].Error != "app_source_failed" {
		t.Fatalf("finite public failure continued or lost its slot: %d attempts, %+v, %+v", calls, schedules, runs)
	}
}
