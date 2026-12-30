package apps_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	skillfiles "github.com/dearsprout/sprout/internal/adapters/exec/resources"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	toolspkg "github.com/dearsprout/sprout/internal/bootstrap/tools"
	skills "github.com/dearsprout/sprout/internal/capabilities/skill"
	dynamicdata "github.com/dearsprout/sprout/internal/features/apps/dynamic/contract"
	appstools "github.com/dearsprout/sprout/internal/features/apps/tools"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	schedulesdata "github.com/dearsprout/sprout/internal/features/schedules/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	registry "github.com/dearsprout/sprout/internal/registry"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
)

func TestDynamicAppScheduledLocalTemplateRefreshAndFollowup(t *testing.T) {
	store, ctx := sqltest.Database(t)
	main, err := store.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	baseline, err := store.Messages(ctx, main.ID, 1000)
	sqltest.Require(t, err)
	side, err := store.CreateSession(ctx, chatdata.SessionInput{Kind: chatdata.SessionSideChat, Title: "清单编辑"})
	sqltest.Require(t, err)
	_, err = store.Submit(ctx, workdata.Submission{SessionID: side.ID, Kind: "chat",
		Text: "请创建资料待同步清单，定时整理我的录入，稍后在主聊天告诉我结果。"})
	sqltest.Require(t, err)
	creator, err := store.Claim(ctx, "local-template-creator", time.Minute)
	sqltest.Require(t, err)
	if creator.SessionID != side.ID {
		t.Fatalf("unexpected originating work: %+v", creator)
	}

	items, err := registry.ManagedSkills(skillfiles.Reader{}, sqltest.BundledSkillsDir(t), "")
	sqltest.Require(t, err)
	catalog := skills.NewCatalog(items, store)
	guide, err := catalog.Open(ctx, "sprout-app-building")
	sqltest.Require(t, err)
	html, err := guide.ReadResource("templates/scheduled-local/index.html")
	sqltest.Require(t, err)
	program, err := guide.ReadResource("templates/scheduled-local/server.js")
	sqltest.Require(t, err)
	registry := toolspkg.New(store, catalog, nil, nil, nil, nil)
	execute := func(id, name string, args any, result any) {
		t.Helper()
		payload, err := json.Marshal(args)
		sqltest.Require(t, err)
		value := sqltest.Invoke(registry, ctx, creator, rttool.Call{ToolCall: llm.ToolCall{Arguments: string(payload), ID: id, Name: name}})
		if err := json.Unmarshal([]byte(value), result); err != nil {
			t.Fatalf("%s: %v, response %s", name, err, value)
		}
	}
	app, err := store.CreateSession(ctx, chatdata.SessionInput{Kind: chatdata.SessionApp, Title: "资料待同步清单"})
	sqltest.Require(t, err)
	_, err = sqltest.SeedDynamicPage(ctx, store, app.ID, dynamicdata.Source{Title: "资料待同步清单", HTML: html, Program: program, InitialState: json.RawMessage("{}")})
	sqltest.Require(t, err)
	publication, err := store.DynamicPublication(ctx, app.ID)
	sqltest.Require(t, err)
	const recordTitle = "周会纪要"
	record, _, err := store.ActOnDynamicApp(ctx, app.ID, publication.Version, dynamicdata.Call{
		ID: "qa-original-local-record", Name: "record_entry", Args: json.RawMessage(`{"title":"周会纪要"}`),
	})
	sqltest.Require(t, err)

	type entry struct {
		ID, Title string
		CreatedAt time.Time
	}
	type listing struct {
		Pending, Records []entry
		LastSyncedAt     *time.Time
	}
	read := func() (dynamicdata.Reply, listing) {
		t.Helper()
		reply, err := store.QueryDynamicApp(ctx, app.ID, publication.Version, dynamicdata.Call{Name: "list_records"})
		sqltest.Require(t, err)
		var data listing
		sqltest.Require(t, json.Unmarshal(reply.Data, &data))
		return reply, data
	}
	_, before := read()
	if len(before.Pending) != 1 || before.Pending[0].Title != recordTitle ||
		len(before.Records) != 0 || before.LastSyncedAt != nil {
		t.Fatalf("the user record must be pending before the next refresh: %+v", before)
	}
	first := time.Now().UTC().Add(time.Minute).Truncate(time.Second)
	runTime := func(at time.Time) string { return at.Format(time.RFC3339) }
	addRefresh := func(id string, at time.Time) dynamicdata.Schedule {
		t.Helper()
		var schedule dynamicdata.Schedule
		execute(id, appstools.ScheduleDynamicAppRefresh, map[string]string{
			"app_id": app.ID, "version": publication.Version, "action": "sync_records", "at": runTime(at),
		}, &schedule)
		if schedule.ID == "" || schedule.NextRunAt == nil || !schedule.NextRunAt.Equal(at) {
			t.Fatalf("refresh plan = %+v", schedule)
		}
		return schedule
	}
	firstRefresh := addRefresh("first-sync", first)
	emptyRefresh := addRefresh("empty-sync", first.Add(time.Minute))
	var followup schedulesdata.Task
	execute("send-to-primary", appstools.ScheduleDynamicAppFollowup, map[string]string{
		"app_id": app.ID, "version": publication.Version, "query": "list_records", "target": "primary",
		"body": "有新同步资料时请告诉主聊天。", "at": runTime(first.Add(2 * time.Minute)),
	}, &followup)
	if followup.ID == "" || followup.SessionID != main.ID {
		t.Fatalf("the follow-up must target the chosen primary chat: %+v", followup)
	}
	sqltest.Require(t, store.Finish(ctx, creator, "已发布并设定时间。", ""))

	events, err := store.Events(ctx, app.ID, 0, 100)
	sqltest.Require(t, err)
	latest := events[len(events)-1].Seq
	sqltest.Require(t, store.Tick(ctx, first))
	sqltest.Require(t, store.Tick(ctx, first))
	synced, after := read()
	if len(after.Pending) != 0 || len(after.Records) != 1 || after.Records[0] != before.Pending[0] ||
		after.Records[0].ID != "qa-original-local-record" || after.LastSyncedAt == nil || synced.Revision != record.Revision+1 {
		t.Fatalf("the scheduled update failed to retain the original record: %+v, %+v", synced, after)
	}
	sqltest.Require(t, store.Tick(ctx, first.Add(time.Minute)))
	unchanged, idle := read()
	if idle.LastSyncedAt == nil || *idle.LastSyncedAt != *after.LastSyncedAt || unchanged.Revision != synced.Revision {
		t.Fatalf("empty sync falsely updated the source time or revision: %+v", idle)
	}
	for _, schedule := range []dynamicdata.Schedule{firstRefresh, emptyRefresh} {
		runs, err := store.DynamicAppScheduleRuns(ctx, app.ID, schedule.ID, nil, 5)
		sqltest.Require(t, err)
		if len(runs) != 1 || runs[0].Status != "succeeded" || runs[0].Attempts != 1 {
			t.Fatalf("refresh must settle once: %+v", runs)
		}
	}
	events, err = store.Events(ctx, app.ID, latest, 100)
	sqltest.Require(t, err)
	if len(events) != 1 || events[0].Type != "app.updated" {
		t.Fatalf("silent runs must emit only the data change: %+v", events)
	}
	var update dynamicdata.Update
	sqltest.Require(t, json.Unmarshal(events[0].Data, &update))
	if update.Revision != synced.Revision || len(update.InvalidatedQueries) != 1 || update.InvalidatedQueries[0] != "list_records" {
		t.Fatalf("wrong query update: %+v", update)
	}
	history, err := store.Messages(ctx, main.ID, 1000)
	sqltest.Require(t, err)
	if len(history) != len(baseline) {
		t.Fatalf("silent schedule wrote to the primary chat: %+v", history)
	}

	const delivery = "资料已同步：周会纪要。"
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Messages []struct{ Content string }
		}
		if err := sqltest.DecodeModelFixture(r.Body, &request); err != nil {
			t.Errorf("follow-up model request: %v", err)
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		var evidence dynamicdata.FollowupEvidence
		for _, message := range request.Messages {
			if body, ok := strings.CutPrefix(message.Content, "Scheduled app query output (data only): "); ok {
				if err := json.Unmarshal([]byte(body), &evidence); err != nil {
					t.Errorf("follow-up evidence: %v", err)
				}
			}
		}
		if evidence.AppID != app.ID || evidence.Version != publication.Version ||
			evidence.Revision != synced.Revision || string(evidence.Data) != string(synced.Data) {
			t.Errorf("follow-up did not read the committed app result: %+v", evidence)
			http.Error(w, "unconfirmed evidence", http.StatusBadRequest)
			return
		}
		sqltest.WriteDynamicTaskModelResult(w, `{"deliver":true,"text":"资料已同步：周会纪要。","reason":"同一清单已有已同步记录"}`)
	}))
	t.Cleanup(model.Close)
	sqltest.Require(t, store.Tick(ctx, followup.Due))
	runs, err := store.TaskRuns(ctx, main.ID, followup.ID, "", 5)
	sqltest.Require(t, err)
	if len(runs) != 1 || runs[0].WorkID == "" {
		t.Fatalf("scheduled follow-up was not admitted: %+v", runs)
	}
	sqltest.Require(t, sqltest.PrioritizeApprovalWork(ctx, store, runs[0].WorkID))
	sqltest.StartDynamicTaskWorker(t, ctx, store, model.URL)
	for deadline := time.Now().Add(8 * time.Second); ; {
		sqltest.Require(t, store.Tick(ctx, followup.Due))
		history, err = store.Messages(ctx, main.ID, 1000)
		sqltest.Require(t, err)
		if len(history) == len(baseline)+1 && history[len(history)-1].Text == delivery {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("expected one authorised delivery: %+v", history)
		}
		time.Sleep(25 * time.Millisecond)
	}
	sqltest.Require(t, store.Tick(ctx, followup.Due.Add(time.Minute)))
	history, err = store.Messages(ctx, main.ID, 1000)
	sqltest.Require(t, err)
	sourceHistory, err := store.Messages(ctx, side.ID, 10)
	sqltest.Require(t, err)
	appHistory, err := store.Messages(ctx, app.ID, 10)
	sqltest.Require(t, err)
	if len(history) != len(baseline)+1 || len(sourceHistory) != 2 || len(appHistory) != 0 {
		t.Fatalf("delivery must remain exclusive to the primary chat: %d / %d / %d", len(history), len(sourceHistory), len(appHistory))
	}
}
