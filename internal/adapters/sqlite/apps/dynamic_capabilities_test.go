package apps_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	sqlite "github.com/dearsprout/sprout/internal/adapters/sqlite"
	appsstore "github.com/dearsprout/sprout/internal/adapters/sqlite/apps"
	"github.com/dearsprout/sprout/internal/bootstrap/testdata/runtimetest"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	"github.com/dearsprout/sprout/internal/features/apps/dynamic"
	dynamicdata "github.com/dearsprout/sprout/internal/features/apps/dynamic/contract"
	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/runtime/llm/llmtest"
	permissions "github.com/dearsprout/sprout/internal/security/review/permission"
	"github.com/dearsprout/sprout/internal/shared/media"
)

func setDynamicPublicSearchFixturePermission(ctx context.Context, store *sqlite.Store, appID, scheduleID, mode string) error {
	snapshot, err := store.PermissionSnapshot(ctx)
	if err != nil {
		return err
	}
	return store.SetDynamicPublicSearchPermission(ctx, appID, scheduleID, permissions.RuleChange{
		Revision: snapshot.Revision, Mode: mode,
	})
}

func appSourceFixture() dynamicdata.Source {
	return dynamicdata.Source{Title: "公开主题", HTML: "<!doctype html><head></head><body>资料</body>",
		InitialState: json.RawMessage(`{"count":0}`),
		Program: `return {queries:{latest:({state})=>state},actions:{
  refresh:async ({state, tool},args)=>{
   const reply=await tool.search(args.query||"观测"+(args.bind?state.count:""));
   if(reply.status==="failed")return {state,data:reply};
   return {state:{...state,title:reply.results[0].title},data:{count:state.count}};
  },
  increment:({state})=>({state:{...state,count:state.count+1}})
 }}`,
		Capabilities: []dynamicdata.Capability{{Action: "refresh", Uses: []string{"search"}}}}
}

const readySource = `{"status":"ready","results":[{"title":"有出处的资料","url":"https://example.org","snippet":"原文"}]}`

func TestDynamicAppSchedulesPermissionsAndFailure(t *testing.T) {
	store, ctx := sqltest.Database(t)
	primary, err := store.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	before, err := store.Messages(ctx, primary.ID, 100)
	sqltest.Require(t, err)
	pub := sqltest.PublishDynamicTaskFixture(t, ctx, store, appSourceFixture())
	due := time.Now().Add(-time.Minute)
	var calls atomic.Int32
	var mode string
	store.BindCapabilities = func(context.Context) dynamicdata.Host {
		return func(ctx context.Context, _, _ string, r dynamicdata.Request) (json.RawMessage, error) {
			calls.Add(1)
			if r.Value != "页面参数" {
				t.Error("lost public query")
			}
			switch mode {
			case "failure":
				return json.RawMessage(`{"status":"failed","reason":"请求超时","code":"timeout"}`), nil
			case "revoked":
				if err := setDynamicPublicSearchFixturePermission(ctx, store, pub.AppID, "revoked", "deny"); err != nil {
					return nil, err
				}
				if err := setDynamicPublicSearchFixturePermission(ctx, store, pub.AppID, "revoked", "default"); err != nil {
					return nil, err
				}
			case "republished":
				src := appSourceFixture()
				src.Title = "新版"
				_, err := sqltest.SeedDynamicPage(ctx, store, pub.AppID, src)
				if err != nil {
					return nil, err
				}
			}
			return json.RawMessage(readySource), nil
		}
	}
	for _, tc := range []struct{ name, want string }{{"allowed", ""}, {"failure", "app_source_failed"}, {"denied", "app_public_search_permission_denied"}, {"revoked", "app_public_search_permission_denied"}, {"republished", "publication_changed"}} {
		mode = tc.name
		_, _, err := sqltest.SeedDynamicSchedule(ctx, store, pub.AppID, dynamicdata.ScheduleInput{ID: mode, Version: pub.Version, Action: "refresh", Args: json.RawMessage(`{"query":"页面参数"}`), RunAt: &due})
		sqltest.Require(t, err)
		if mode == "denied" {
			sqltest.Require(t, setDynamicPublicSearchFixturePermission(ctx, store, pub.AppID, mode, "deny"))
		}
		sqltest.Require(t, store.TickDynamicAppSchedules(ctx, due))
		sqltest.Require(t, store.TickDynamicCapabilities(ctx, due))
		runs, err := store.DynamicAppScheduleRuns(ctx, pub.AppID, mode, nil, 10)
		sqltest.Require(t, err)
		if len(runs) != 1 || runs[0].Error != tc.want {
			t.Fatalf("%s runs %+v", mode, runs)
		}
		view, err := appsstore.DynamicSnapshot(ctx, store.Pool, pub.AppID)
		sqltest.Require(t, err)
		if !strings.Contains(string(view.State), "有出处的资料") {
			t.Fatal(mode, string(view.State))
		}
	}
	after, err := store.Messages(ctx, primary.ID, 100)
	sqltest.Require(t, err)
	if calls.Load() != 4 || len(before) != len(after) {
		t.Fatal("permission or silence", calls.Load())
	}
}

func TestDynamicActionJoinDisconnectAndStateReplay(t *testing.T) {
	for _, bind := range []bool{false, true} {
		store, ctx := sqltest.Database(t)
		pub := sqltest.PublishDynamicTaskFixture(t, ctx, store, appSourceFixture())
		var calls atomic.Int32
		entered, release := make(chan struct{}), make(chan struct{})
		store.BindCapabilities = func(context.Context) dynamicdata.Host {
			return func(ctx context.Context, _, _ string, r dynamicdata.Request) (json.RawMessage, error) {
				if calls.Add(1) == 1 {
					close(entered)
				}
				select {
				case <-release:
				case <-ctx.Done():
					return nil, ctx.Err()
				}
				return json.RawMessage(readySource), nil
			}
		}
		args, _ := json.Marshal(map[string]bool{"bind": bind})
		call := dynamicdata.Call{ID: "same", Name: "refresh", Args: args}
		disconnected, cancel := context.WithCancel(ctx)
		done := make(chan error, 1)
		go func() {
			_, _, err := store.ActOnDynamicApp(disconnected, pub.AppID, pub.Version, call)
			done <- err
		}()
		select {
		case <-entered:
		case <-time.After(4 * time.Second):
			t.Fatal("no dispatch")
		}
		cancel()
		if !errors.Is(<-done, context.Canceled) {
			t.Fatal("disconnect blocked")
		}
		go func() {
			reply, created, err := store.ActOnDynamicApp(ctx, pub.AppID, pub.Version, call)
			if created || err == nil && string(reply.Data) != `{"count":1}` {
				t.Errorf("joined: %+v created %v", reply, created)
			}
			done <- err
		}()
		_, _, err := store.ActOnDynamicApp(ctx, pub.AppID, pub.Version, dynamicdata.Call{ID: "same", Name: "increment"})
		if !errors.Is(err, dynamicdata.ErrActionIDConflict) {
			t.Fatal(err)
		}
		_, _, err = store.ActOnDynamicApp(ctx, pub.AppID, pub.Version, dynamicdata.Call{ID: "other", Name: "increment"})
		sqltest.Require(t, err)
		close(release)
		err = <-done
		if bind && !errors.Is(err, dynamicdata.ErrStateChanged) || !bind && err != nil {
			t.Fatal(bind, err)
		}
		if !bind {
			_, created, err := store.ActOnDynamicApp(ctx, pub.AppID, pub.Version, call)
			if err != nil || created {
				t.Fatal("receipt", err)
			}
		}
		if calls.Load() != 1 {
			t.Fatal("repeated provider operation")
		}
	}
}

func TestDynamicImageOwnershipRecoveryAndDelete(t *testing.T) {
	store, ctx := sqltest.Database(t)
	source := appSourceFixture()
	source.Program = `return {queries:{latest:({state})=>({src:"sprout-image:"+state.id})},actions:{
  draw:async ({state,tool})=>{const img=await tool.generateImage("日落");return {state:{id:img.imageId},data:img}}
 }}`
	source.Capabilities = []dynamicdata.Capability{{Action: "draw", Uses: []string{"image"}}}
	pub := sqltest.PublishDynamicTaskFixture(t, ctx, store, source)
	var calls atomic.Int32
	host := dynamic.Services{Images: store, Generate: func(context.Context, media.ImageRequest) ([]byte, error) {
		calls.Add(1)
		var b bytes.Buffer
		err := jpeg.Encode(&b, image.NewRGBA(image.Rect(0, 0, 512, 512)), nil)
		return b.Bytes(), err
	}}
	call := dynamicdata.Call{ID: "draw1", Name: "draw"}
	store.BindCapabilities = func(context.Context) dynamicdata.Host {
		return func(ctx context.Context, app, key string, r dynamicdata.Request) (json.RawMessage, error) {
			_, err := host.Invoke(ctx, app, key, r)
			if err != nil {
				return nil, err
			}
			return nil, context.Canceled
		}
	}
	_, _, err := store.ActOnDynamicApp(ctx, pub.AppID, pub.Version, call)
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	store.BindCapabilities = func(context.Context) dynamicdata.Host { return host.Invoke }
	reply, created, err := store.ActOnDynamicApp(ctx, pub.AppID, pub.Version, call)
	sqltest.Require(t, err)
	var result struct{ ImageID string }
	sqltest.Require(t, json.Unmarshal(reply.Data, &result))
	if !created || result.ImageID == "" || calls.Load() != 1 {
		t.Fatal("image recovery", string(reply.Data), calls.Load())
	}
	if _, err := store.AppImage(ctx, "other", result.ImageID, false); err == nil {
		t.Fatal("shared private image")
	}
	got, err := store.QueryDynamicApp(ctx, pub.AppID, pub.Version, dynamicdata.Call{Name: "latest"})
	sqltest.Require(t, err)
	if !strings.Contains(string(got.Data), "data:image/jpeg;base64,") || len(got.Data) > dynamicdata.MaxResult {
		t.Fatal("unexpanded image")
	}
	model := &llmtest.Script{Replies: []llmtest.Reply{{Response: llm.Response{Message: llm.Assistant(`{"caption":"日落"}`)}}}}
	host.Run = runtimetest.New(model, nil).Run
	host.Background = agent.Agent{ID: "app_inference", Model: agent.Model{Ref: "test/background", ImageInput: true}}
	describe := dynamicdata.Request{Kind: "inference", Value: "图片描述", Options: json.RawMessage(fmt.Sprintf(`{"prompt":"概括图片","schema":{"type":"object"},"images":[%q]}`, result.ImageID))}
	if _, err = host.Invoke(ctx, "other", "unknown", describe); !errors.Is(err, dynamicdata.ErrOperationFailed) {
		t.Fatal("accepted image from another app", err)
	}
	caption, err := host.Invoke(ctx, pub.AppID, "same_app", describe)
	sqltest.Require(t, err)
	if !bytes.Contains(caption, []byte("日落")) || len(model.Requests) != 1 || len(model.Requests[0].Messages[0].Parts) != 2 || model.Requests[0].Messages[0].Parts[1].Image == nil {
		t.Fatalf("missing local image: %s", caption)
	}
	for i := range 31 {
		sqltest.Require(t, store.SaveAppImage(ctx, pub.AppID, fmt.Sprintf("%032x", i), []byte("i"), []byte("p")))
	}
	_, err = store.AppImage(ctx, pub.AppID, result.ImageID, false)
	sqltest.Require(t, err)
	filled, _, err := store.ActOnDynamicApp(ctx, pub.AppID, pub.Version, dynamicdata.Call{ID: "draw2", Name: "draw"})
	sqltest.Require(t, err)
	if !bytes.Contains(filled.Data, []byte(`"code":"quota"`)) || calls.Load() != 1 {
		t.Fatal("full app still sent generator request", string(filled.Data))
	}
	sqltest.Require(t, store.DeleteSession(ctx, pub.AppID))
	var n int
	sqltest.Require(t, store.Pool.QueryRowContext(ctx, `SELECT count(*) FROM app_images`).Scan(&n))
	if n == 0 {
		t.Fatal("image lost after app deletion")
	}
	if _, err := store.AppImage(ctx, pub.AppID, result.ImageID, false); err == nil {
		t.Fatal("deleted app media exposed")
	}
}

func TestDynamicParallelCallsSurviveRetry(t *testing.T) {
	s, ctx := sqltest.Database(t)
	src := appSourceFixture()
	src.Program = `return {queries:{q:()=>1},actions:{refresh:async({tool,state})=>{
  const [a,b]=await Promise.all([tool.search('A'),tool.search('B')])
  return {state,data:[a.status,b.status]}
 }}}`
	pub := sqltest.PublishDynamicTaskFixture(t, ctx, s, src)
	var a, b atomic.Int32
	s.BindCapabilities = func(context.Context) dynamicdata.Host {
		return func(ctx context.Context, app, key string, r dynamicdata.Request) (json.RawMessage, error) {
			if r.Value == "A" {
				a.Add(1)
			} else if b.Add(1) == 1 {
				return nil, context.Canceled
			}
			return json.RawMessage(readySource), nil
		}
	}
	call := dynamicdata.Call{ID: "retry", Name: "refresh"}
	if _, _, err := s.ActOnDynamicApp(ctx, pub.AppID, pub.Version, call); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	reply, _, err := s.ActOnDynamicApp(ctx, pub.AppID, pub.Version, call)
	if err != nil || string(reply.Data) != `["ready","ready"]` || a.Load() != 1 || b.Load() != 2 {
		t.Fatal(err, string(reply.Data), a.Load(), b.Load())
	}
}

func TestDynamicCapabilityInheritance(t *testing.T) {
	s, ctx := sqltest.Database(t)
	src := appSourceFixture()
	pub := sqltest.PublishDynamicTaskFixture(t, ctx, s, src)
	src.Title = "改版"
	src.Capabilities = nil
	edited, err := sqltest.SeedDynamicPage(ctx, s, pub.AppID, src)
	if err != nil || len(edited.Capabilities) != 1 {
		t.Fatal(edited, err)
	}
	src.Capabilities = []dynamicdata.Capability{}
	cleared, err := sqltest.SeedDynamicPage(ctx, s, pub.AppID, src)
	if err != nil || len(cleared.Capabilities) != 0 || cleared.Version == edited.Version {
		t.Fatal(cleared, err)
	}
	_, _, err = s.ActOnDynamicApp(ctx, pub.AppID, cleared.Version, dynamicdata.Call{ID: "no_grant", Name: "refresh"})
	if !errors.Is(err, dynamicdata.ErrCapabilityForbidden) {
		t.Fatal(err)
	}
}
