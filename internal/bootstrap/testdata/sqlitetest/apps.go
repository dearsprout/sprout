package sqlitetest

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	appsstore "github.com/dearsprout/sprout/internal/adapters/sqlite/apps"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	"net/http"
	"testing"

	inference "github.com/dearsprout/sprout/internal/adapters/model"
	"github.com/dearsprout/sprout/internal/adapters/sqlite"
	skills "github.com/dearsprout/sprout/internal/capabilities/skill"
	dynamicdata "github.com/dearsprout/sprout/internal/features/apps/dynamic/contract"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
)

func SeedDynamicPage(ctx context.Context, s *sqlite.Store, id string, source dynamicdata.Source) (dynamicdata.Publication, error) {
	if source.Capabilities == nil {
		_, previous, err := s.CurrentDynamicAppDefinition(ctx, id)
		if err != nil && !errors.Is(err, recorderr.ErrNotFound) {
			return dynamicdata.Publication{}, err
		}
		source.Capabilities = previous.Capabilities
	}
	source, def, err := s.Rules.Programs.InspectSource(ctx, source)
	if err != nil {
		return dynamicdata.Publication{}, err
	}
	var page dynamicdata.Publication
	err = s.Write(ctx, func(tx *common.Tx) error {
		var err error
		page, err = appsstore.PublishDynamic(ctx, tx, id, source, def, sql.NullString{}, sql.NullString{}, nil)
		return err
	})
	return page, err
}

func SeedDynamicSchedule(ctx context.Context, s *sqlite.Store, id string, in dynamicdata.ScheduleInput) (dynamicdata.Schedule, bool, error) {
	if in.ID == "" {
		in.ID = recorderr.NewID()
	}
	var schedule dynamicdata.Schedule
	var created bool
	err := s.Write(ctx, func(tx *common.Tx) error {
		var err error
		schedule, created, err = appsstore.InsertDynamicSchedule(ctx, tx, id, in)
		return err
	})
	return schedule, created, err
}

var DynamicTaskFixture = dynamicdata.Source{
	Title: "应用后台任务",
	HTML:  "<!doctype html><html lang=\"zh-CN\"><head></head><body>结果</body></html>",
	Program: `return {
	  queries: {total: ({state}) => ({count: state.count})},
	  actions: {
	    begin: async ({state, agent}, args) => {
          await agent.spawnTask("Compute 4 + 6 for this App.",{expectsAction:args.callback || "save"});
          return {state,data:null};
        },
        save: ({state}, args) => {
      if (!Number.isInteger(args.count)) return {state, data: {error: "无效数据"}};
	      return {state: {...state, count: args.count}, data: null, invalidatedQueries: ["total"]};
	    },
	    other: ({state}) => ({state: {...state, count: 999}, data: null}),
	  }
	};`,
	InitialState: json.RawMessage(`{"count":0}`),
	Capabilities: []dynamicdata.Capability{{Uses: []string{"task"}, Action: "begin", ExpectsAction: "save"}},
}

func PublishDynamicTaskFixture(t *testing.T, ctx context.Context, s *sqlite.Store, source dynamicdata.Source) dynamicdata.Publication {
	t.Helper()
	app, err := s.CreateSession(ctx, chatdata.SessionInput{Kind: chatdata.SessionApp, Title: "任务应用"})
	Require(t, err)
	publication, err := SeedDynamicPage(ctx, s, app.ID, source)
	Require(t, err)
	return publication
}

func BeginDynamicTaskFixture(t *testing.T, ctx context.Context, s *sqlite.Store, publication dynamicdata.Publication, id string) dynamicdata.TaskHandle {
	t.Helper()
	reply, created, err := s.ActOnDynamicApp(ctx, publication.AppID, publication.Version, dynamicdata.Call{Name: "begin", ID: id})
	Require(t, err)
	if !created || reply.Task == nil {
		t.Fatalf("task action did not return an admitted task: %+v, created %v", reply, created)
	}
	return *reply.Task
}

func StartDynamicTaskWorker(t *testing.T, ctx context.Context, s *sqlite.Store, endpoint string) {
	t.Helper()
	StartDynamicTaskWorkerWithSkills(t, ctx, s, endpoint, nil)
}

func StartDynamicTaskWorkerWithSkills(t *testing.T, ctx context.Context, s *sqlite.Store, endpoint string, catalog *skills.Catalog) {
	t.Helper()
	workerCtx, stop := context.WithCancel(ctx)
	done := make(chan error, 1)
	worker := NewRuntime(s, inference.Config{Endpoint: endpoint, Model: "scope-fixture"}, catalog, nil, nil, nil)
	go func() { done <- worker.Run(workerCtx) }()
	t.Cleanup(func() {
		stop()
		Require(t, <-done)
	})
}

func WriteDynamicTaskModelResult(w http.ResponseWriter, text string) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{
		"finish_reason": "stop", "message": map[string]any{"role": "assistant", "content": text},
	}}})
}

var DynamicScheduleFixture = dynamicdata.Source{
	Title:        "计划刷新",
	HTML:         "<!doctype html><html lang=\"zh-CN\"><head></head><body>刷新结果</body></html>",
	InitialState: json.RawMessage(`{"count":0}`),
	Program: `return {
	  queries: { total: ({state}) => ({count: state.count}) },
	  actions: {
	    add: ({state}, {amount}) => ({state: {count: state.count + amount}, data: null, invalidatedQueries: ["total"]}),
	    fail: () => { throw Error("implementation detail"); }
	  }
	};`,
}

func PublishDynamicScheduleFixture(t *testing.T, s *sqlite.Store, ctx context.Context) dynamicdata.Publication {
	t.Helper()
	app, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "应用刷新", Kind: chatdata.SessionApp})
	Require(t, err)
	publication, err := SeedDynamicPage(ctx, s, app.ID, DynamicScheduleFixture)
	Require(t, err)
	return publication
}
