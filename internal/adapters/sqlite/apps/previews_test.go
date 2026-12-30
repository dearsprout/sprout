package apps_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"log/slog"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/chromium"
	"github.com/dearsprout/sprout/internal/adapters/sqlite"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"

	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	appsdata "github.com/dearsprout/sprout/internal/features/apps/contract"
	dynamicdata "github.com/dearsprout/sprout/internal/features/apps/dynamic/contract"
	appPreview "github.com/dearsprout/sprout/internal/features/apps/preview"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	ideasdata "github.com/dearsprout/sprout/internal/features/ideas/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	server "github.com/dearsprout/sprout/internal/transport/http"
)

type previewRenderer func(context.Context, appsdata.PreviewSource, appsdata.PreviewVariant) ([]byte, error)

func (f previewRenderer) RenderAppPreview(ctx context.Context, source appsdata.PreviewSource, variant appsdata.PreviewVariant) ([]byte, error) {
	return f(ctx, source, variant)
}

func TestPublishedAppPreviewsWithChromium(t *testing.T) {
	executable := os.Getenv("SPROUT_TEST_CHROMIUM")
	if executable == "" {
		t.Skip("set SPROUT_TEST_CHROMIUM for published page renders")
	}
	store, ctx := sqltest.Database(t)
	service := appPreview.New(store, chromium.New(chromium.Config{Executable: executable, ProfileDir: filepath.Join(t.TempDir(), "profiles")}))
	static, err := store.CreateSession(ctx, chatdata.SessionInput{Kind: chatdata.SessionApp, Title: "周末计划"})
	sqltest.Require(t, err)
	_, err = sqltest.PublishHTML(ctx, store, static.ID, "周末计划", "去公园散步 看看树木和湖面")
	sqltest.Require(t, err)
	staticImage, err := service.Image(ctx, static.ID, appsdata.PreviewVariant{Layout: "desktop", Theme: "light"})
	sqltest.Require(t, err)
	dynamic, err := store.CreateSession(ctx, chatdata.SessionInput{Kind: chatdata.SessionApp, Title: "阅读进度"})
	sqltest.Require(t, err)
	html, err := os.ReadFile("../../../../extensions/skills/sprout-app-building/templates/progress/index.html")
	sqltest.Require(t, err)
	program, err := os.ReadFile("../../../../extensions/skills/sprout-app-building/templates/progress/server.js")
	sqltest.Require(t, err)
	pub, err := sqltest.SeedDynamicPage(ctx, store, dynamic.ID, dynamicdata.Source{Title: "阅读进度", HTML: string(html), Program: string(program)})
	sqltest.Require(t, err)
	empty, err := service.Image(ctx, dynamic.ID, appsdata.PreviewVariant{Layout: "desktop", Theme: "light"})
	sqltest.Require(t, err)
	_, _, err = store.ActOnDynamicApp(ctx, dynamic.ID, pub.Version, dynamicdata.Call{Name: "add_item", ID: "preview-item", Args: json.RawMessage(`{"title":"读完第十二章"}`)})
	sqltest.Require(t, err)
	filled, err := service.Image(ctx, dynamic.ID, appsdata.PreviewVariant{Layout: "desktop", Theme: "light"})
	sqltest.Require(t, err)
	dark, err := service.Image(ctx, dynamic.ID, appsdata.PreviewVariant{Layout: "desktop", Theme: "dark"})
	sqltest.Require(t, err)
	origin, err := store.CreateSession(ctx, chatdata.SessionInput{Kind: chatdata.SessionSideChat})
	sqltest.Require(t, err)
	reading, err := store.ExecuteIdea(ctx, "short-story-practice", ideasdata.ExecuteInput{SessionID: origin.ID, RequestID: recorderr.NewID(), Mode: ideasdata.Full})
	sqltest.Require(t, err)
	reading = sqltest.CompleteIdeaBuild(t, store, ctx, reading)
	readingImage, err := service.Image(ctx, reading.App.ID, appsdata.PreviewVariant{Layout: "desktop", Theme: "light"})
	sqltest.Require(t, err)
	if dir := os.Getenv("SPROUT_TEST_PREVIEW_OUTPUT"); dir != "" {
		sqltest.Require(t, os.MkdirAll(dir, 0700))
		for name, data := range map[string][]byte{"static": staticImage.PNG, "dynamic-light": filled.PNG, "dynamic-dark": dark.PNG, "reading": readingImage.PNG} {
			sqltest.Require(t, os.WriteFile(filepath.Join(dir, name+".png"), data, 0600))
		}
	}
	if bytes.Equal(empty.PNG, filled.PNG) || bytes.Equal(filled.PNG, dark.PNG) {
		t.Fatalf("saved state/theme did not change rendered pixels: stateEqual=%v themeEqual=%v", bytes.Equal(empty.PNG, filled.PNG), bytes.Equal(filled.PNG, dark.PNG))
	}

}

func previewPNG(t *testing.T) []byte {
	t.Helper()
	return sizedPreviewPNG(t, 1440, 900)
}

func sizedPreviewPNG(t *testing.T, width, height int) []byte {
	t.Helper()
	var b bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	for i := range 12 {
		for j := range 12 {
			img.Set(i, j, color.RGBA{R: 255, A: 255})
			img.Set(width-1-i, height-1-j, color.RGBA{B: 255, A: 255})
		}
	}
	sqltest.Require(t, png.Encode(&b, img))
	return b.Bytes()
}

type previewReadCounter struct {
	*sqlite.Store
	reads int
}

func (c *previewReadCounter) AppPreviewSource(ctx context.Context, id string) (appsdata.PreviewSource, error) {
	c.reads++
	return c.Store.AppPreviewSource(ctx, id)
}

func (c *previewReadCounter) LoadAppPreview(ctx context.Context, id string, v appsdata.PreviewVariant) (appsdata.PreviewImage, error) {
	c.reads++
	return c.Store.LoadAppPreview(ctx, id, v)
}

func TestAppPreviewHTTPCachePublicationAndDeletion(t *testing.T) {
	store, ctx := sqltest.Database(t)
	app, err := store.CreateSession(ctx, chatdata.SessionInput{Kind: chatdata.SessionApp, Title: "预览"})
	sqltest.Require(t, err)
	input := "真实内容 不是第一张附件"
	_, err = sqltest.PublishHTML(ctx, store, app.ID, app.Title, input)
	sqltest.Require(t, err)
	var renders atomic.Int32
	pngData := previewPNG(t)
	phonePNG := sizedPreviewPNG(t, 780, 520)
	render := previewRenderer(func(_ context.Context, source appsdata.PreviewSource, variant appsdata.PreviewVariant) ([]byte, error) {
		renders.Add(1)
		if !bytes.Contains([]byte(source.HTML), []byte("真实内容")) {
			t.Fatal("wrong preview source")
		}
		if variant.Layout == "phone" {
			return phonePNG, nil
		}
		return pngData, nil
	})
	tracked := &previewReadCounter{Store: store}
	service := appPreview.New(tracked, render)
	handler := server.New(store, server.Config{AppPreviews: service})
	request := func(theme, etag string, want int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest("GET", "/api/v1/apps/"+app.ID+"/_preview/thumbnail?theme="+theme, nil)
		req.Host = "localhost"
		req.Header.Set("If-None-Match", etag)
		before := tracked.reads
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if want == 304 && (tracked.reads != before || w.Body.Len() != 0 || w.Header().Get("ETag") == "" || w.Header().Get("Cache-Control") != "private, no-cache") {
			t.Fatal("304 read full preview or lost cache headers", tracked.reads-before, w.Header())
		}
		if w.Code != want {
			t.Fatalf("HTTP %d want %d: %s", w.Code, want, w.Body.String())
		}
		return w
	}
	first := request("light", "", 200)
	img, err := png.Decode(first.Body)
	sqltest.Require(t, err)
	red, _, _, _ := img.At(0, 0).RGBA()
	_, _, blue, _ := img.At(639, 399).RGBA()
	if img.Bounds() != image.Rect(0, 0, 640, 400) || red != 65535 || blue != 65535 || first.Header().Get("Content-Type") != "image/png" {
		t.Fatal("wrong preview response")
	}
	var original appsdata.PreviewImage
	sqltest.Require(t, store.Pool.QueryRowContext(ctx, `SELECT data_json FROM session_resources WHERE session_id=?1 AND kind='app_preview_source' AND resource_id='light'`, app.ID).Scan(common.JsonInto(&original)))
	if !bytes.Equal(pngData, original.PNG) || first.Header().Get("ETag") != fmt.Sprintf("%q", original.Key) {
		t.Fatal("original lost or has different key")
	}
	request("light", first.Header().Get("ETag"), 304)
	// A fresh service must reuse the persisted cache, including with no renderer.
	_, err = appPreview.New(store, nil).Image(ctx, app.ID, appsdata.PreviewVariant{Layout: "desktop", Theme: "light"})
	sqltest.Require(t, err)
	if renders.Load() != 1 {
		t.Fatal("cache miss")
	}
	request("light&layout=desktop", `"other", W/`+first.Header().Get("ETag"), 304)
	for _, layout := range []string{"", "tablet", "phone&layout=desktop"} {
		request("light&layout="+layout, "", 400)
	}
	phone := request("light&layout=phone", first.Header().Get("ETag"), 200)
	if !bytes.Equal(phone.Body.Bytes(), phonePNG) || phone.Header().Get("ETag") == first.Header().Get("ETag") {
		t.Fatal("phone layout shared desktop pixels or cache key")
	}
	request("light&layout=phone", phone.Header().Get("ETag"), 304)
	request("light", first.Header().Get("ETag"), 304)
	request("dark", "", 200)
	input = "真实内容 内容变更"
	_, err = sqltest.PublishHTML(ctx, store, app.ID, app.Title, input)
	sqltest.Require(t, err)
	updated := request("light", first.Header().Get("ETag"), 200)
	if updated.Header().Get("ETag") == first.Header().Get("ETag") || renders.Load() != 4 {
		t.Fatal("publication/theme did not invalidate preview")
	}
	request("invalid", "", 400)
	sqltest.Require(t, store.DeleteSession(ctx, app.ID))
	request("light", updated.Header().Get("ETag"), 404)
	_, err = store.LoadAppPreview(ctx, app.ID, appsdata.PreviewVariant{Layout: "desktop", Theme: "light"})
	if !errors.Is(err, recorderr.ErrNotFound) {
		t.Fatalf("deleted preview: %v", err)
	}
}

func TestDynamicPreviewUsesImmutableReadOnlyState(t *testing.T) {
	store, ctx := sqltest.Database(t)
	app, err := store.CreateSession(ctx, chatdata.SessionInput{Kind: chatdata.SessionApp, Title: "进度"})
	sqltest.Require(t, err)
	html, err := os.ReadFile("../../../../extensions/skills/sprout-app-building/templates/progress/index.html")
	sqltest.Require(t, err)
	program, err := os.ReadFile("../../../../extensions/skills/sprout-app-building/templates/progress/server.js")
	sqltest.Require(t, err)
	pub, err := sqltest.SeedDynamicPage(ctx, store, app.ID, dynamicdata.Source{Title: "进度", HTML: string(html), Program: string(program)})
	sqltest.Require(t, err)
	before, err := store.AppPreviewSource(ctx, app.ID)
	sqltest.Require(t, err)
	preview := appPreview.New(store, nil)
	variant := appsdata.PreviewVariant{Layout: "desktop", Theme: "light"}
	firstKey, err := preview.Key(ctx, app.ID, variant)
	sqltest.Require(t, err)
	_, _, err = store.ActOnDynamicApp(ctx, app.ID, pub.Version, dynamicdata.Call{Name: "add_item", ID: "add-once", Args: json.RawMessage(`{"title":"新增事项"}`)})
	sqltest.Require(t, err)
	old, err := before.Query(ctx, "list_items", json.RawMessage(`{}`))
	sqltest.Require(t, err)
	if bytes.Contains(old, []byte("新增事项")) {
		t.Fatal("snapshot read newer state")
	}
	_, err = before.Query(ctx, "add_item", json.RawMessage(`{"title":"非法写入"}`))
	if err == nil {
		t.Fatal("preview invoked an action as a query")
	}
	after, err := store.AppPreviewSource(ctx, app.ID)
	sqltest.Require(t, err)
	nextKey, err := preview.Key(ctx, app.ID, variant)
	sqltest.Require(t, err)
	if nextKey == firstKey {
		t.Fatal("dynamic state reused preview key")
	}
	current, err := after.Query(ctx, "list_items", json.RawMessage(`{}`))
	sqltest.Require(t, err)
	if before.Version == after.Version || !bytes.Contains(current, []byte("新增事项")) || bytes.Contains(current, []byte("非法写入")) {
		t.Fatalf("snapshot version/state: %s", current)
	}
	// A publication changing during capture cannot be saved as its predecessor.
	service := appPreview.New(store, previewRenderer(func(_ context.Context, _ appsdata.PreviewSource, _ appsdata.PreviewVariant) ([]byte, error) {
		_, _, err = store.ActOnDynamicApp(ctx, app.ID, pub.Version, dynamicdata.Call{Name: "add_item", ID: "during-render", Args: json.RawMessage(`{"title":"并发更新"}`)})
		sqltest.Require(t, err)
		return previewPNG(t), nil
	}))
	_, err = service.Image(ctx, app.ID, appsdata.PreviewVariant{Layout: "desktop", Theme: "light"})
	if !errors.Is(err, appsdata.ErrPreviewChanged) {
		t.Fatalf("changed capture: %v", err)
	}
	_, err = store.LoadAppPreview(ctx, app.ID, appsdata.PreviewVariant{Layout: "desktop", Theme: "light"})
	if !errors.Is(err, recorderr.ErrNotFound) {
		t.Fatal("stale capture saved")
	}
}

func TestAppPreviewFinishesStartedRenderAfterClientCancellation(t *testing.T) {
	store, ctx := sqltest.Database(t)
	app, err := store.CreateSession(ctx, chatdata.SessionInput{Kind: chatdata.SessionApp, Title: "预览"})
	sqltest.Require(t, err)
	_, err = sqltest.PublishHTML(ctx, store, app.ID, "预览", "标题 正文")
	sqltest.Require(t, err)
	client, cancel := context.WithCancel(ctx)
	defer cancel()
	service := appPreview.New(store, previewRenderer(func(renderCtx context.Context, _ appsdata.PreviewSource, _ appsdata.PreviewVariant) ([]byte, error) {
		cancel()
		if _, bounded := renderCtx.Deadline(); !bounded || renderCtx.Err() != nil {
			t.Fatal("render lost its server budget")
		}
		return previewPNG(t), nil
	}))
	first, err := service.Image(client, app.ID, appsdata.PreviewVariant{Layout: "desktop", Theme: "light"})
	sqltest.Require(t, err)
	cached, err := appPreview.New(store, nil).Image(ctx, app.ID, appsdata.PreviewVariant{Layout: "desktop", Theme: "light"})
	sqltest.Require(t, err)
	if first.Key != cached.Key || !bytes.Equal(first.PNG, cached.PNG) {
		t.Fatal("cancelled render was not persisted")
	}
}

func TestAppPreviewCommittedChangesRefreshReferencedChats(t *testing.T) {
	store, ctx := sqltest.Database(t)
	app, err := store.CreateSession(ctx, chatdata.SessionInput{Kind: chatdata.SessionApp, Title: "进度"})
	sqltest.Require(t, err)
	chat, err := store.CreateSession(ctx, chatdata.SessionInput{Kind: chatdata.SessionSideChat})
	sqltest.Require(t, err)
	unrelated, err := store.CreateSession(ctx, chatdata.SessionInput{Kind: chatdata.SessionSideChat})
	sqltest.Require(t, err)
	html, err := os.ReadFile("../../../../extensions/skills/sprout-app-building/templates/progress/index.html")
	sqltest.Require(t, err)
	program, err := os.ReadFile("../../../../extensions/skills/sprout-app-building/templates/progress/server.js")
	sqltest.Require(t, err)
	sqltest.Require(t, store.Write(ctx, func(tx *common.Tx) error {
		for range 2 {
			if _, err := transaction.AppendCardMessage(ctx, tx, chat.ID, "", chatdata.Message{Role: "assistant", Text: "进度", Cards: []chatdata.Card{{Kind: "app", ID: app.ID, Title: "进度"}}}); err != nil {
				return err
			}
		}
		return nil
	}))
	pngData := previewPNG(t)
	phonePNG := sizedPreviewPNG(t, 780, 520)
	var calls atomic.Int32
	unblock := make(chan struct{})
	started := make(chan struct{})
	service := appPreview.New(store, previewRenderer(func(ctx context.Context, src appsdata.PreviewSource, variant appsdata.PreviewVariant) ([]byte, error) {
		if calls.Add(1) == 1 {
			close(started)
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-unblock:
			}
		}
		if variant.Layout == "phone" {
			return phonePNG, nil
		}
		return pngData, nil
	}))
	var scheduled atomic.Int32
	store.SetAppChangeHandler(func(id string, state bool) { scheduled.Add(1); service.Schedule(id, state) })
	err = store.Write(ctx, func(tx *common.Tx) error { tx.AppChanged(app.ID, true); return recorderr.ErrConflict })
	if !errors.Is(err, recorderr.ErrConflict) || scheduled.Load() != 0 {
		t.Fatal("rollback scheduled a preview")
	}
	worker, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { defer close(done); service.Run(worker, slog.Default()) }()
	defer func() { cancel(); <-done }()
	pub, err := sqltest.SeedDynamicPage(ctx, store, app.ID, dynamicdata.Source{Title: "进度", HTML: string(html), Program: string(program)})
	sqltest.Require(t, err)
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("publication did not schedule preview")
	}
	close(unblock)
	ready := func(session string) int {
		events, err := store.Events(ctx, session, 0, 100)
		sqltest.Require(t, err)
		var count int
		for _, e := range events {
			if e.Type != "app.updated" {
				continue
			}
			var change struct {
				AppID        string
				PreviewReady bool
			}
			sqltest.Require(t, json.Unmarshal(e.Data, &change))
			if change.PreviewReady && change.AppID == app.ID {
				count++
			}
		}
		return count
	}
	wait := func(n int) {
		t.Helper()
		end := time.Now().Add(6 * time.Second)
		for ready(chat.ID) < n && time.Now().Before(end) {
			time.Sleep(25 * time.Millisecond)
		}
		if ready(app.ID) != n || ready(chat.ID) != n || ready(unrelated.ID) != 0 || int(calls.Load()) != 4*n {
			t.Fatalf("events app=%d chat=%d other=%d renders=%d", ready(app.ID), ready(chat.ID), ready(unrelated.ID), calls.Load())
		}
		for _, layout := range []string{"desktop", "phone"} {
			for _, theme := range []string{"light", "dark"} {
				_, err := appPreview.New(store, nil).Image(ctx, app.ID, appsdata.PreviewVariant{Layout: layout, Theme: theme})
				sqltest.Require(t, err)
			}
		}
	}
	wait(1)
	for i := range 3 {
		_, _, err := store.ActOnDynamicApp(ctx, app.ID, pub.Version, dynamicdata.Call{Name: "add_item", ID: fmt.Sprintf("item-%d", i), Args: json.RawMessage(`{"title":"新增事项"}`)})
		sqltest.Require(t, err)
	}
	wait(2)
	sqltest.Require(t, store.DeleteSession(ctx, app.ID))
}
