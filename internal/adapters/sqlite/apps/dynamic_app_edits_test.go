package apps_test

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	appsdata "github.com/dearsprout/sprout/internal/features/apps/contract"
	dynamicdata "github.com/dearsprout/sprout/internal/features/apps/dynamic/contract"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	"github.com/dearsprout/sprout/internal/features/delegation"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func TestDynamicAppPublicationTransactions(t *testing.T) {
	store, ctx := sqltest.Database(t)
	main, err := store.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	side, err := store.CreateSession(ctx, chatdata.SessionInput{Kind: chatdata.SessionSideChat, Title: "讨论动态应用修改"})
	sqltest.Require(t, err)
	room, err := store.CreateSession(ctx, chatdata.SessionInput{Kind: chatdata.SessionApp, Title: "进度应用"})
	sqltest.Require(t, err)
	const html = `<!doctype html><html><head><title>进度</title></head><body>初版进度</body></html>`
	const program = `return {queries:{progress:({state})=>state},actions:{step:({state})=>({state:{count:state.count+1},data:null})}};`
	source := dynamicdata.Source{Title: room.Title, HTML: html, Program: program, InitialState: json.RawMessage(`{"count":3}`)}
	base, err := sqltest.SeedDynamicPage(ctx, store, room.ID, source)
	sqltest.Require(t, err)
	_, err = store.Submit(ctx, workdata.Submission{SessionID: main.ID, Text: "修改进度"})
	sqltest.Require(t, err)
	parent, err := store.Claim(ctx, "editor", time.Minute)
	sqltest.Require(t, err)
	brief := appsdata.Brief{Kind: "dynamic", Title: "修订阅读进度", Request: parent.Text, AppID: room.ID}
	child, b, src := sqltest.BeginEdit(t, store, ctx, parent, brief)
	if b.Base != base.Version || src.HTML != html || string(src.InitialState) != `{"count":3}` {
		t.Fatal("wrong snapshot", src)
	}
	bad := src
	bad.HTML = strings.Replace(src.HTML, "</body>", "<script>await action()</script></body>", 1)
	if _, err = store.PublishAppBuild(ctx, child, b, bad, appsdata.StaticPage{}); !errors.Is(err, recorderr.ErrInvalid) || !strings.Contains(err.Error(), "script #1") {
		t.Fatal("script check bypassed", err)
	}
	// A normal action committed while the builder was reviewing cannot be lost.
	_, _, err = store.ActOnDynamicApp(ctx, room.ID, base.Version, dynamicdata.Call{Name: "step", ID: "step-1", Args: json.RawMessage("{}")})
	sqltest.Require(t, err)
	src.HTML = strings.Replace(src.HTML, "初版进度", "修订阅读进度", 1)
	if _, err := store.PublishAppBuild(ctx, child, b, src, appsdata.StaticPage{}); !errors.Is(err, recorderr.ErrInvalid) {
		t.Fatal("accepted a changed page with the previous reviews", err)
	}
	sqltest.MarkReviewed(&b, src)
	sqltest.Require(t, store.SaveAppBuild(ctx, child, b))
	b, err = store.PublishAppBuild(ctx, child, b, src, appsdata.StaticPage{})
	sqltest.Require(t, err)
	stored, err := store.LoadAppBuild(ctx, child)
	sqltest.Require(t, err)
	if stored.Version != b.Version || stored.Published != room.ID {
		t.Fatal("lost receipt")
	}
	sqltest.FinishBuild(t, store, ctx, child, b)
	got, err := store.QueryDynamicApp(ctx, room.ID, b.Version, dynamicdata.Call{Name: "progress"})
	sqltest.Require(t, err)
	if string(got.Data) != `{"count":4}` {
		t.Fatal("overwrote concurrent action", string(got.Data))
	}
	old, err := store.DynamicResource(ctx, room.ID, base.Version)
	sqltest.Require(t, err)
	if old != html {
		t.Fatal("mutated old version")
	}
	_, err = store.Submit(ctx, workdata.Submission{SessionID: side.ID, Text: "继续编辑"})
	sqltest.Require(t, err)
	parent, err = store.Claim(ctx, "other-editor", time.Minute)
	sqltest.Require(t, err)
	child, b, src = sqltest.BeginEdit(t, store, ctx, parent, brief)
	source.Title = "并发换版"
	_, err = sqltest.SeedDynamicPage(ctx, store, room.ID, source)
	sqltest.Require(t, err)
	if _, err := store.PublishAppBuild(ctx, child, b, src, appsdata.StaticPage{}); !errors.Is(err, dynamicdata.ErrPublicationChanged) {
		t.Fatalf("stale overwrite: %v", err)
	}
	if _, err := store.SubmitAppBuild(ctx, child, "nested", brief, delegation.Policy{}.Prepare); err == nil {
		t.Fatal("nested builder")
	}
}
