package goals_test

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	goalsdata "github.com/dearsprout/sprout/internal/features/goals/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	server "github.com/dearsprout/sprout/internal/transport/http"
)

func TestOwnerGoalDirectory(t *testing.T) {
	s, ctx := sqltest.Database(t)
	handler := server.New(s, server.Config{})
	const pref = "/api/v1"
	const directory = pref + "/goals/snapshot"
	request := func(method, url, body string, status int, result any) {
		t.Helper()
		response := sqltest.ReadingRequest(ctx, handler, method, url, body)
		if response.Code != status {
			t.Fatalf("%s %s returned %d, want %d: %s", method, url, response.Code, status, response.Body)
		}
		if result != nil {
			sqltest.Require(t, json.Unmarshal(response.Body.Bytes(), result))
		}
	}
	snapshot := func() goalsdata.OwnerSnapshot {
		t.Helper()
		var result goalsdata.OwnerSnapshot
		request(http.MethodGet, directory, "", 200, &result)
		return result
	}
	if empty := snapshot(); empty.Goals == nil || empty.Tracking == nil || empty.Revision != 0 {
		t.Fatalf("empty directory: %+v", empty)
	}
	request(http.MethodPost, directory, "{}", 405, nil)
	request(http.MethodGet, pref+"/goals/events?afterSeq=-1", "", 400, nil)
	cross := httptest.NewRequest(http.MethodGet, "http://127.0.0.1"+directory, nil)
	cross.Header.Set("Origin", "https://elsewhere.example")
	denied := httptest.NewRecorder()
	handler.ServeHTTP(denied, cross)
	if denied.Code != 403 {
		t.Fatalf("owner directory bypassed same-origin access: %d", denied.Code)
	}
	cross = httptest.NewRequest(http.MethodGet, "http://127.0.0.1"+pref+"/goals/events", nil)
	cross.Header.Set("Origin", "https://elsewhere.example")
	denied = httptest.NewRecorder()
	handler.ServeHTTP(denied, cross)
	if denied.Code != 403 {
		t.Fatalf("owner event stream bypassed same-origin access: %d", denied.Code)
	}

	primary, err := s.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	createSession := func(kind chatdata.SessionKind, title string) chatdata.Session {
		t.Helper()
		session, err := s.CreateSession(ctx, chatdata.SessionInput{Kind: kind, Title: title})
		sqltest.Require(t, err)
		return session
	}
	side := createSession(chatdata.SessionSideChat, "活跃旁聊")
	app := createSession(chatdata.SessionApp, "应用")
	archived := createSession(chatdata.SessionSideChat, "归档旁聊")
	path := func(sessionID string) string { return pref + "/sessions/" + sessionID + "/goals" }
	create := func(sessionID, id, body string) goalsdata.Goal {
		t.Helper()
		var result goalsdata.Goal
		request(http.MethodPost, path(sessionID), fmt.Sprintf(`{"id":%q,"body":%q}`, id, body), 201, &result)
		return result
	}
	commonID := recorderr.NewID()
	mainGoal := create(primary.ID, commonID, "主聊普通目标")
	sideGoal := create(side.ID, commonID, "旁聊普通目标")
	appGoal := create(app.ID, recorderr.NewID(), "应用普通目标")
	archiveGoal := create(archived.ID, recorderr.NewID(), "归档来源仍有目标")
	track := func(sessionID, body, key string) goalsdata.Goal {
		t.Helper()
		item, err := s.CreateTrackingGoal(ctx, sessionID, goalsdata.Creation{Body: body}, key)
		sqltest.Require(t, err)
		return item
	}
	mainTracking := track(primary.ID, "主聊追踪", "common-tracker")
	sideTracking := track(side.ID, "旁聊追踪", "common-tracker")
	archiveTracking := track(archived.ID, "归档来源仍可追踪", "archive-tracker")
	archive := true
	_, err = s.ChangeSession(ctx, archived.ID, chatdata.SessionChange{Archived: &archive})
	sqltest.Require(t, err)

	first := snapshot()
	if first.Revision == 0 || len(first.Goals) != 4 || len(first.Tracking) != 3 {
		t.Fatalf("unexpected goals directory: %+v", first)
	}
	assertOwners := func(items []goalsdata.OwnedGoal, source goalsdata.Source, expected map[string]goalsdata.Goal) {
		t.Helper()
		for _, item := range items {
			want, present := expected[item.SessionID]
			if !present || item.Source != source || !reflect.DeepEqual(item.Goal, want) {
				t.Fatalf("unexpected goal owner or source: %+v", item)
			}
			delete(expected, item.SessionID)
		}
		if len(expected) != 0 {
			t.Fatalf("missing goal owners: %+v", expected)
		}
	}
	assertOwners(first.Goals, goalsdata.UserGoal, map[string]goalsdata.Goal{
		primary.ID: mainGoal, side.ID: sideGoal, app.ID: appGoal, archived.ID: archiveGoal,
	})
	assertOwners(first.Tracking, goalsdata.AssistantTracking, map[string]goalsdata.Goal{
		primary.ID: mainTracking, side.ID: sideTracking, archived.ID: archiveTracking,
	})

	var raw json.RawMessage
	request(http.MethodGet, path(side.ID)+"/snapshot", "", 200, &raw)
	if strings.Contains(string(raw), `"sessionId"`) || strings.Contains(string(raw), `"主聊普通目标"`) {
		t.Fatalf("legacy scoped snapshot changed: %s", raw)
	}
	var legacy []goalsdata.Goal
	request(http.MethodGet, path(side.ID), "", 200, &legacy)
	if len(legacy) != 1 || !reflect.DeepEqual(legacy[0], sideGoal) {
		t.Fatalf("legacy goal list changed: %+v", legacy)
	}
	request(http.MethodGet, path(archived.ID)+"/snapshot", "", 404, nil)
	request(http.MethodGet, path(archived.ID)+"/"+archiveGoal.ID+"/entries", "", 200, nil)
	request(http.MethodGet, path(primary.ID)+"/"+archiveGoal.ID+"/entries", "", 404, nil)
	request(http.MethodPatch, path(primary.ID)+"/"+archiveGoal.ID, `{"revision":1,"status":"completed"}`, 404, nil)
	request(http.MethodPatch, directory, `{"revision":1,"status":"completed"}`, 405, nil)
	if repeat := create(primary.ID, commonID, mainGoal.Body); !reflect.DeepEqual(repeat, mainGoal) {
		t.Fatalf("duplicate create changed goal: %+v", repeat)
	}
	request(http.MethodPost, path(primary.ID), fmt.Sprintf(`{"id":%q,"body":"different"}`, commonID), 409, nil)
	if repeat := track(side.ID, "同一事项", "common-tracker"); !reflect.DeepEqual(repeat, sideTracking) {
		t.Fatalf("duplicate tracking changed goal: %+v", repeat)
	}
	if again := snapshot(); !reflect.DeepEqual(first, again) {
		t.Fatal("reads, replays or scope rejections changed the directory or cursor")
	}

	api := httptest.NewServer(handler)
	t.Cleanup(api.Close)
	read := openOwnerGoalSSE(t, api, fmt.Sprint(first.Revision), "")
	var completed goalsdata.Goal
	request(http.MethodPatch, path(archived.ID)+"/"+archiveGoal.ID, `{"revision":1,"status":"completed"}`, 200, &completed)
	event := read()
	if event.Seq <= first.Revision || event.SessionID != archived.ID || event.GoalID != archiveGoal.ID ||
		event.Change != "updated" || event.EntryID != "" || completed.Status != goalsdata.Completed {
		t.Fatalf("archived origin update disagrees with owner SSE: %+v, %+v", event, completed)
	}
	request(http.MethodPatch, path(archived.ID)+"/"+archiveGoal.ID, `{"revision":1,"status":"active"}`, 409, nil)
	entryID := recorderr.NewID()
	for range 2 {
		_, err := s.AppendGoalEntry(ctx, side.ID, sideGoal.ID, entryID, "旁聊的新进展")
		sqltest.Require(t, err)
	}
	if _, err := s.AppendGoalEntry(ctx, side.ID, sideGoal.ID, entryID, "修改同一条进展"); err == nil {
		t.Fatal("accepted conflicting progress")
	}
	resumed := openOwnerGoalSSE(t, api, "0", fmt.Sprint(event.Seq))()
	if resumed.Seq <= event.Seq || resumed.SessionID != side.ID || resumed.GoalID != sideGoal.ID ||
		resumed.Change != "progress_added" || resumed.EntryID != entryID || snapshot().Revision != resumed.Seq {
		t.Fatalf("resume repeated a mutation or used the wrong cursor: %+v", resumed)
	}

	deleteCandidate := createSession(chatdata.SessionSideChat, "删除用旁聊")
	create(deleteCandidate.ID, recorderr.NewID(), "删除用目标")
	deletedRevision := snapshot().Revision
	request(http.MethodDelete, pref+"/sessions/"+deleteCandidate.ID, "", 204, nil)
	after := snapshot()
	if len(after.Goals) != 4 || after.Revision != resumed.Seq || after.Revision >= deletedRevision {
		t.Fatalf("deleted origin survived or cursor lost its persisted meaning: %+v", after)
	}
	inventory, err := s.SessionInventoryEvents(ctx, 0)
	sqltest.Require(t, err)
	if last := inventory[len(inventory)-1]; last.SessionID != deleteCandidate.ID || last.Operation != "deleted" {
		t.Fatalf("session deletion notification missing: %+v", last)
	}
	afterDelete := openOwnerGoalSSE(t, api, fmt.Sprint(after.Revision), fmt.Sprint(deletedRevision))
	request(http.MethodPatch, path(primary.ID)+"/"+commonID, `{"revision":1,"status":"paused"}`, 200, nil)
	if next := afterDelete(); next.Seq <= deletedRevision || next.SessionID != primary.ID || next.GoalID != commonID {
		t.Fatalf("new mutation did not advance the pre-deletion cursor: %+v", next)
	}
}

func openOwnerGoalSSE(t *testing.T, api *httptest.Server, after, lastID string) func() goalsdata.OwnerEvent {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	t.Cleanup(cancel)
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, api.URL+"/api/v1/goals/events?afterSeq="+after, nil)
	sqltest.Require(t, err)
	request.Header.Set("Last-Event-ID", lastID)
	response, err := api.Client().Do(request)
	sqltest.Require(t, err)
	t.Cleanup(func() { _ = response.Body.Close() })
	if response.StatusCode != 200 || !strings.HasPrefix(response.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("owner SSE status %d: %s", response.StatusCode, response.Header.Get("Content-Type"))
	}
	scanner := bufio.NewScanner(response.Body)
	if !scanner.Scan() || scanner.Text() != ": connected" {
		t.Fatalf("owner SSE did not send connected: %v", scanner.Err())
	}
	return func() goalsdata.OwnerEvent {
		t.Helper()
		var name, id string
		for scanner.Scan() {
			line := scanner.Text()
			if value, ok := strings.CutPrefix(line, "event: "); ok {
				name = value
			}
			if value, ok := strings.CutPrefix(line, "id: "); ok {
				id = value
			}
			if value, ok := strings.CutPrefix(line, "data: "); ok {
				var event goalsdata.OwnerEvent
				sqltest.Require(t, json.Unmarshal([]byte(value), &event))
				if name != "goal.updated" || id != fmt.Sprint(event.Seq) || event.At.IsZero() {
					t.Fatalf("invalid owner SSE frame %s %s %+v", name, id, event)
				}
				cancel()
				return event
			}
		}
		t.Fatalf("owner SSE event not received: %v", scanner.Err())
		return goalsdata.OwnerEvent{}
	}
}
