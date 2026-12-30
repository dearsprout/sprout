package apps_test

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"image/png"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	icons "github.com/dearsprout/sprout/internal/features/icons"
	ideasdata "github.com/dearsprout/sprout/internal/features/ideas/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	server "github.com/dearsprout/sprout/internal/transport/http"
)

func TestAppIconCacheAndLazyAssignment(t *testing.T) {
	s, ctx := sqltest.Database(t)
	app := server.New(s, server.Config{})
	var room chatdata.Session
	sqltest.Require(t, json.Unmarshal(sqltest.PCRequest(t, app, "POST", "/api/v1/sessions", `{"kind":"app","title":"阅读进度"}`, 201), &room))
	path := "/api/v1/apps/" + room.ID + "/_icon"
	if room.Icon == nil || room.Icon.URL != path || room.Icon.ETag != icons.ETag("open_book") {
		t.Fatal(room.Icon)
	}
	get := func(tag string, want int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest("GET", "http://localhost"+path, nil)
		req.Header.Set("If-None-Match", tag)
		w := httptest.NewRecorder()
		app.ServeHTTP(w, req)
		if w.Code != want || w.Header().Get("Cache-Control") != "private, no-cache" {
			t.Fatal(w.Code, w.Header())
		}
		return w
	}
	first := get("", 200)
	etag := first.Header().Get("ETag")
	cfg, err := png.DecodeConfig(bytes.NewReader(first.Body.Bytes()))
	sqltest.Require(t, err)
	if cfg.Width != 256 || cfg.Height != 256 || first.Header().Get("Content-Type") != "image/png" ||
		etag != fmt.Sprintf("%q", room.Icon.ETag) || room.Icon.ETag != fmt.Sprintf("%x", sha256.Sum256(first.Body.Bytes())) {
		t.Fatal(first.Header(), cfg)
	}
	for _, tag := range []string{etag, `"extra", W/` + etag, "*"} {
		if hit := get(tag, 304); hit.Body.Len() != 0 || hit.Header().Get("ETag") != etag {
			t.Fatal("invalid 304", hit.Header())
		}
	}
	var renamed chatdata.Session
	sqltest.Require(t, json.Unmarshal(sqltest.PCRequest(t, app, "PATCH", "/api/v1/sessions/"+room.ID, `{"title":"旅行计划"}`, 200), &renamed))
	if renamed.Icon == nil || *renamed.Icon != *room.Icon {
		t.Fatal("rename replaced icon")
	}
	get(etag, 304)
	sqltest.Require(t, s.DeleteSession(ctx, room.ID))
	get(etag, 404)
}

func TestAppIconBackfillDoesNotChangePublication(t *testing.T) {
	s, ctx := sqltest.Database(t)
	app := server.New(s, server.Config{})
	room, err := s.CreateSession(ctx, chatdata.SessionInput{Kind: chatdata.SessionApp, Title: "X-17"})
	sqltest.Require(t, err)
	page, err := sqltest.PublishHTML(ctx, s, room.ID, "X-17", "天气预报 明日气温")
	sqltest.Require(t, err)
	root := "/api/v1/apps/" + room.ID + "/publication"
	{
		path := root
		var p struct {
			Icon    *chatdata.AppIcon
			Version string
		}
		sqltest.Require(t, json.Unmarshal(sqltest.PCRequest(t, app, "GET", path, "", 200), &p))
		if p.Icon == nil || p.Icon.ETag != icons.ETag("sun_behind_cloud") || p.Version != page.Version {
			t.Fatalf("%s %+v", path, p)
		}
	}
	var count int
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT count(*) FROM session_resources WHERE session_id=? AND kind='app_icon'`, room.ID).Scan(&count))
	if count != 1 {
		t.Fatal("expected one assigned icon", count)
	}
	unchanged, err := s.StaticPage(ctx, room.ID, "")
	sqltest.Require(t, err)
	if !unchanged.Verify(room.ID, page.Version) {
		t.Fatal("changed publication")
	}
}

func TestAppIconChangeProjectsCurrentCardsAndEvents(t *testing.T) {
	s, ctx := sqltest.Database(t)
	chat, err := s.CreateSession(ctx, chatdata.SessionInput{Kind: chatdata.SessionSideChat})
	sqltest.Require(t, err)
	x, err := s.ExecuteIdea(ctx, "short-story-practice", ideasdata.ExecuteInput{SessionID: chat.ID, RequestID: recorderr.NewID(), Mode: ideasdata.Full})
	sqltest.Require(t, err)
	x = sqltest.CompleteIdeaBuild(t, s, ctx, x)
	id := x.App.ID
	app := server.New(s, server.Config{})
	root := "/api/v1/apps/" + id
	endpoint := "/api/v1/sessions/" + chat.ID
	sqltest.PCRequest(t, app, "GET", "/api/v1/apps/"+chat.ID+"/_icon", "", 404)
	initial, err := s.DynamicPublication(ctx, id)
	sqltest.Require(t, err)
	var revision int64
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, "SELECT revision FROM apps WHERE app_id=?", id).Scan(&revision))
	change := func(name string, rollback bool) error {
		return s.Write(ctx, func(tx *common.Tx) error {
			if err := transaction.PublishAppIcon(ctx, tx, id, name, true); err != nil {
				return err
			}
			if rollback {
				return recorderr.ErrConflict
			}
			return nil
		})
	}
	if !errors.Is(change("rocket", true), recorderr.ErrConflict) {
		t.Fatal("expected rollback")
	}
	if !errors.Is(change("../bad", false), recorderr.ErrInvalid) {
		t.Fatal("accepted invalid name")
	}
	sqltest.Require(t, change("rocket", false))
	sqltest.Require(t, change("rocket", false))
	sqltest.Require(t, change("", false))
	current := chatdata.AppIcon{URL: root + "/_icon", ETag: icons.ETag("rocket")}
	check := func(v *chatdata.AppIcon) {
		t.Helper()
		if v == nil || *v != current {
			t.Fatalf("expected latest icon, got %+v", v)
		}
	}
	latest, err := s.DynamicPublication(ctx, id)
	sqltest.Require(t, err)
	var after int64
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, "SELECT revision FROM apps WHERE app_id=?", id).Scan(&after))
	if initial.Version != latest.Version || revision != after {
		t.Fatal("icon changed dynamic publication or state")
	}
	body, err := json.Marshal(ideasdata.ExecuteInput{SessionID: chat.ID, RequestID: x.RequestID, Mode: ideasdata.Full})
	sqltest.Require(t, err)
	var execution ideasdata.Execution
	sqltest.Require(t, json.Unmarshal(sqltest.PCRequest(t, app, "POST", "/api/v1/ideas/"+x.IdeaID+"/execute", string(body), 201), &execution))
	check(execution.App.Icon)
	if execution.ID != x.ID || execution.App.Page != "dynamic" {
		t.Fatal(execution)
	}
	var list []chatdata.Session
	sqltest.Require(t, json.Unmarshal(sqltest.PCRequest(t, app, "GET", "/api/v1/sessions?kind=app", "", 200), &list))
	check(list[0].Icon)
	var cardMessageID string
	for _, path := range []string{endpoint + "/messages", endpoint + "/messages?around=" + x.AssistantMessageID} {
		var msgs []chatdata.Message
		sqltest.Require(t, json.Unmarshal(sqltest.PCRequest(t, app, "GET", path, "", 200), &msgs))
		cardMessageID = msgs[len(msgs)-1].ID
		check(msgs[len(msgs)-1].Cards[0].Icon)
	}
	for _, session := range []string{chat.ID, id} {
		events, err := s.Events(ctx, session, 0, 200)
		sqltest.Require(t, err)
		n := 0
		for _, e := range events {
			if e.Type == "app.updated" && string(e.Data) == `{"appId":"`+id+`","iconChanged":true}` {
				n++
			}
		}
		if n != 1 {
			t.Fatalf("expected one committed change for %s, got %d", session, n)
		}
	}
	// Replay the original messages over the real stream, after changing their target.
	instance := httptest.NewServer(app)
	defer instance.Close()
	client := instance.Client()
	client.Timeout = 5 * time.Second
	res, err := client.Get(instance.URL + endpoint + "/events")
	sqltest.Require(t, err)
	defer res.Body.Close()
	lines := bufio.NewScanner(res.Body)
	card, idea, updated := false, false, false
	messageUpdates := 0
	for lines.Scan() {
		line, ok := strings.CutPrefix(lines.Text(), "data: ")
		if !ok {
			continue
		}
		var event struct {
			Type string
			Data struct {
				Cards       []chatdata.Card
				App         chatdata.Session
				State       string
				IconChanged bool
				Icon        *chatdata.AppIcon
			}
		}
		sqltest.Require(t, json.Unmarshal([]byte(line), &event))
		for _, ref := range event.Data.Cards {
			if ref.Kind == "app" {
				check(ref.Icon)
				if event.Type == "message.updated" {
					messageUpdates++
				}
				card = true
			}
		}
		if event.Type == "idea.updated" && event.Data.State == "completed" {
			check(event.Data.App.Icon)
			if event.Data.App.Page != "dynamic" {
				t.Fatalf("replayed idea app page: %q", event.Data.App.Page)
			}
			idea = true
		}
		if event.Data.IconChanged {
			check(event.Data.Icon)
			updated = true
			break
		}
	}
	if !card || !idea || !updated {
		t.Fatal("missing SSE projection", card, idea, updated, lines.Err())
	}
	res.Body.Close()
	if messageUpdates != 1 {
		t.Fatalf("icon change updated %d messages", messageUpdates)
	}
	events, err := s.Events(ctx, chat.ID, 0, 100)
	sqltest.Require(t, err)
	_, err = s.Pool.ExecContext(ctx, "DELETE FROM session_resources WHERE session_id=? AND kind='app_icon'", id)
	sqltest.Require(t, err)
	for range 2 {
		_, err = s.AppIconNames(ctx, []string{id})
		sqltest.Require(t, err)
	}
	tail, err := s.Events(ctx, chat.ID, events[len(events)-1].Seq, 100)
	sqltest.Require(t, err)
	if len(tail) != 1 || tail[0].Type != "message.updated" || sqltest.EventMessage(t, tail[0]).ID != cardMessageID {
		t.Fatalf("backfill: %+v", tail)
	}
	sqltest.Require(t, s.DeleteSession(ctx, id))
	tombstone := sqltest.PCRequest(t, app, "GET", endpoint+"/messages", "", 200)
	if bytes.Contains(tombstone, []byte(`"icon":`)) || bytes.Contains(tombstone, []byte(current.ETag)) {
		t.Fatalf("deleted reference: %s", tombstone)
	}
}
