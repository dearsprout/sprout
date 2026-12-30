package apps_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	"github.com/dearsprout/sprout/internal/features/apps"
	appsdata "github.com/dearsprout/sprout/internal/features/apps/contract"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/job"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func TestStaticBuilderEditPreservesHistoryAndFencesLease(t *testing.T) {
	store, ctx := sqltest.Database(t)
	main, err := store.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	room, err := store.CreateSession(ctx, chatdata.SessionInput{Kind: chatdata.SessionApp, Title: "卡片"})
	sqltest.Require(t, err)
	old, err := sqltest.PublishHTML(ctx, store, room.ID, room.Title, "旧内容 正文")
	sqltest.Require(t, err)
	_, err = store.Submit(ctx, workdata.Submission{SessionID: main.ID, Text: "修改清单"})
	sqltest.Require(t, err)
	parent, err := store.Claim(ctx, "edit-card", time.Minute)
	sqltest.Require(t, err)
	child, b, src := sqltest.BeginEdit(t, store, ctx, parent, appsdata.Brief{Kind: "static", AppID: room.ID, Title: "新清单", Request: parent.Text})
	if b.Base != old.Version || !strings.Contains(src.HTML, "旧内容") {
		t.Fatal("incorrect base")
	}
	src.HTML = `<!doctype html><html lang="zh-CN"><head></head><body>新内容</body></html>`
	page, err := apps.BuildStaticHTML(ctx, room.ID, src.Title, src.HTML)
	sqltest.Require(t, err)
	sqltest.MarkReviewed(&b, src)
	sqltest.Require(t, store.SaveAppBuild(ctx, child, b))
	expired := child
	expired.Generation++
	if _, err := store.PublishAppBuild(ctx, expired, b, src, page); !errors.Is(err, job.ErrLease) {
		t.Fatalf("lease bypass: %v", err)
	}
	b, err = store.PublishAppBuild(ctx, child, b, src, page)
	sqltest.Require(t, err)
	sqltest.FinishBuild(t, store, ctx, child, b)
	for _, version := range []string{old.Version, ""} {
		read, err := store.StaticPage(ctx, room.ID, version)
		sqltest.Require(t, err)
		if version == "" && read.Publication.Version != b.Version || version != "" && len(read.Publication.Resources) != 1 {
			t.Fatal("publication lost")
		}
	}
}

func TestStaticPublicationRejectsInvalidInlineScript(t *testing.T) {
	store, ctx := sqltest.Database(t)
	app, err := store.CreateSession(ctx, chatdata.SessionInput{Kind: chatdata.SessionApp, Title: "静态校验"})
	sqltest.Require(t, err)
	_, err = sqltest.PublishHTML(ctx, store, app.ID, app.Title, `<script>await action()</script>`)
	if !errors.Is(err, recorderr.ErrInvalid) || !strings.Contains(err.Error(), "script #1 (classic) line 1, column 1") {
		t.Fatalf("invalid static script: %v", err)
	}
	if _, err := store.StaticPage(ctx, app.ID, ""); !errors.Is(err, recorderr.ErrNotFound) {
		t.Fatalf("unexpected publication: %v", err)
	}
}
