package apps_test

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	server "github.com/dearsprout/sprout/internal/transport/http"
)

type pageBatchStore struct {
	*sqlite.Store
	batches [][]string
}

func (s *pageBatchStore) AppPages(ctx context.Context, ids []string) (map[string]string, error) {
	s.batches = append(s.batches, ids)
	return s.Store.AppPages(ctx, ids)
}

func TestSessionPageBatchAndSingleResponses(t *testing.T) {
	s, ctx := sqltest.Database(t)
	store := &pageBatchStore{Store: s}
	api := server.New(store, server.Config{})
	create := func(kind chatdata.SessionKind) string {
		t.Helper()
		room, err := s.CreateSession(ctx, chatdata.SessionInput{Kind: kind})
		sqltest.Require(t, err)
		return room.ID
	}
	chat, plain := create(chatdata.SessionSideChat), create(chatdata.SessionApp)
	dynamic, static := create(chatdata.SessionApp), create(chatdata.SessionApp)
	_, err := sqltest.SeedDynamicPage(ctx, s, dynamic, sqltest.DynamicScheduleFixture)
	sqltest.Require(t, err)
	_, err = sqltest.PublishHTML(ctx, s, static, "静态页", "内容")
	sqltest.Require(t, err)
	type session struct {
		ID   string
		Page json.RawMessage
	}
	var list []session
	sqltest.Require(t, json.Unmarshal(sqltest.PCRequest(t, api, "GET", "/api/v1/sessions", "", 200), &list))
	want := map[string]string{chat: "", plain: "", dynamic: `"dynamic"`, static: `"static"`}
	if len(store.batches) != 1 || len(store.batches[0]) != 3 || len(list) != len(want) {
		t.Fatalf("batches=%v sessions=%+v", store.batches, list)
	}
	for _, item := range list {
		if page, ok := want[item.ID]; !ok || string(item.Page) != page {
			t.Fatalf("session %s page=%s, want %s", item.ID, item.Page, page)
		}
		delete(want, item.ID)
	}
	var existing, renamed session
	sqltest.Require(t, json.Unmarshal(sqltest.PCRequest(t, api, "POST", "/api/v1/sessions", `{"kind":"app","id":"`+dynamic+`"}`, 201), &existing))
	sqltest.Require(t, json.Unmarshal(sqltest.PCRequest(t, api, "PATCH", "/api/v1/sessions/"+static, `{"title":"新标题"}`, 200), &renamed))
	if string(existing.Page) != `"dynamic"` || string(renamed.Page) != `"static"` {
		t.Fatalf("existing=%+v renamed=%+v", existing, renamed)
	}
}

func TestSessionPageChangesFollowCurrentPublication(t *testing.T) {
	s, ctx := sqltest.Database(t)
	room, err := s.CreateSession(ctx, chatdata.SessionInput{Kind: chatdata.SessionApp})
	sqltest.Require(t, err)
	id := room.ID
	api := server.New(s, server.Config{})
	instance := httptest.NewServer(api)
	defer instance.Close()
	client := instance.Client()
	client.Timeout = 10 * time.Second
	res, err := client.Get(instance.URL + "/api/v1/sessions/events")
	sqltest.Require(t, err)
	defer res.Body.Close()
	lines := bufio.NewScanner(res.Body)
	var cursor int64
	check := func(operation, page string, dynamicStatus, staticStatus int) {
		t.Helper()
		path := "/api/v1/apps/" + id
		sqltest.PCRequest(t, api, "GET", path+"/dynamic", "", dynamicStatus)
		sqltest.PCRequest(t, api, "GET", path+"/publication", "", staticStatus)
		var list []chatdata.Session
		sqltest.Require(t, json.Unmarshal(sqltest.PCRequest(t, api, "GET", "/api/v1/sessions?kind=app", "", 200), &list))
		if operation == "deleted" {
			if len(list) != 0 {
				t.Fatal("deleted session still listed")
			}
		} else if len(list) != 1 || list[0].Page != page {
			t.Fatalf("sessions=%+v want page %q", list, page)
		}
		events, err := s.SessionInventoryEvents(ctx, cursor)
		sqltest.Require(t, err)
		if operation == "" && len(events) == 0 {
			return
		}
		if len(events) != 1 || events[0].Operation != operation {
			t.Fatalf("inventory=%+v, want %q", events, operation)
		}
		cursor = events[0].Revision
		for lines.Scan() {
			data, ok := strings.CutPrefix(lines.Text(), "data: ")
			if !ok {
				continue
			}
			var e chatdata.SessionEvent
			sqltest.Require(t, json.Unmarshal([]byte(data), &e))
			if e.SessionID != id || e.Operation != operation || e.Revision != cursor || e.Page != page ||
				(page == "" && strings.Contains(data, `"page":`)) {
				t.Fatalf("SSE %s, want %q page %q", data, operation, page)
			}
			return
		}
		t.Fatalf("missing directory event %q: %v", operation, lines.Err())
	}
	check("created", "", 404, 404)
	source := sqltest.DynamicScheduleFixture
	old, err := sqltest.SeedDynamicPage(ctx, s, id, source)
	sqltest.Require(t, err)
	check("page_changed", "dynamic", 200, 404)
	source.Title += "新版"
	pub, err := sqltest.SeedDynamicPage(ctx, s, id, source)
	sqltest.Require(t, err)
	const remove = "DELETE FROM app_publications WHERE app_id=? AND publication_id=?"
	_, err = s.Pool.ExecContext(ctx, remove, id, old.Version)
	sqltest.Require(t, err)
	// Both current rows exist. Dynamic takes precedence until its publication is removed.
	_, err = sqltest.PublishHTML(ctx, s, id, "备选", "静态内容")
	sqltest.Require(t, err)
	check("", "dynamic", 200, 200)
	err = s.Write(ctx, func(tx *common.Tx) error {
		if _, err := tx.ExecContext(ctx, remove, id, pub.Version); err != nil {
			return err
		}
		return recorderr.ErrConflict
	})
	if !errors.Is(err, recorderr.ErrConflict) {
		t.Fatal(err)
	}
	check("", "dynamic", 200, 200)
	_, err = s.Pool.ExecContext(ctx, remove, id, pub.Version)
	sqltest.Require(t, err)
	check("page_changed", "static", 404, 200)
	sqltest.Require(t, s.DeleteResource(ctx, id, transaction.StaticAppCurrent, "current"))
	check("page_changed", "", 404, 404)
	page, err := sqltest.PublishHTML(ctx, s, id, "再次发布", "其他内容")
	sqltest.Require(t, err)
	check("page_changed", "static", 404, 200)
	sqltest.Require(t, s.DeleteResource(ctx, id, transaction.StaticAppVersion, page.Version))
	check("page_changed", "", 404, 404)
	sqltest.Require(t, s.DeleteSession(ctx, id))
	check("deleted", "", 404, 404)
}

func TestSessionPageOmitsUnreadablePublications(t *testing.T) {
	s, ctx := sqltest.Database(t)
	api := server.New(s, server.Config{})
	valid := sqltest.PublishDynamicScheduleFixture(t, s, ctx)
	bad := sqltest.PublishDynamicScheduleFixture(t, s, ctx)
	room, err := s.CreateSession(ctx, chatdata.SessionInput{Kind: chatdata.SessionApp})
	sqltest.Require(t, err)
	_, err = sqltest.PublishHTML(ctx, s, room.ID, "静态页", "完整性校验")
	sqltest.Require(t, err)
	_, err = s.Pool.ExecContext(ctx, `UPDATE session_resources SET data_json=json_set(data_json,'$.files."index.html"','YQ==')
		WHERE session_id=? AND kind=?`, room.ID, transaction.StaticAppVersion)
	sqltest.Require(t, err)
	_, err = s.Pool.ExecContext(ctx, `UPDATE app_publications SET definition_json='[]' WHERE app_id=?`, bad.AppID)
	sqltest.Require(t, err)
	pages, err := s.RecentAppPages(ctx, 6)
	sqltest.Require(t, err)
	if len(pages) != 1 || pages[0].HTML != sqltest.DynamicScheduleFixture.HTML {
		t.Fatal("style context must exclude both unreadable publications")
	}
	sqltest.PCRequest(t, api, "GET", "/api/v1/apps/"+room.ID+"/publication", "", 500)
	sqltest.PCRequest(t, api, "GET", "/api/v1/apps/"+bad.AppID+"/dynamic", "", 500)
	var list []chatdata.Session
	sqltest.Require(t, json.Unmarshal(sqltest.PCRequest(t, api, "GET", "/api/v1/sessions?kind=app", "", 200), &list))
	want := map[string]string{valid.AppID: "dynamic", bad.AppID: "", room.ID: ""}
	if len(list) != len(want) {
		t.Fatalf("sessions=%+v", list)
	}
	for _, session := range list {
		if session.Page != want[session.ID] || session.Icon == nil {
			t.Fatalf("unexpected session %+v", session)
		}
	}
}
