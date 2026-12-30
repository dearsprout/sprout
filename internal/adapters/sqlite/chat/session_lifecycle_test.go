package chat_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	sqlite "github.com/dearsprout/sprout/internal/adapters/sqlite"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	"github.com/dearsprout/sprout/internal/bootstrap/policies"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	schedulesdata "github.com/dearsprout/sprout/internal/features/schedules/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	server "github.com/dearsprout/sprout/internal/transport/http"
)

func TestPinnedSideChatsKeepRelativeOrder(t *testing.T) {
	s, ctx := sqltest.Database(t)
	api := server.New(s, server.Config{})
	request := func(method, path, body string, want int) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, "http://localhost"+path, strings.NewReader(body)).WithContext(ctx)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		api.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s %s: got %d, want %d: %s", method, path, w.Code, want, w.Body.String())
		}
		return w
	}
	const base = "/api/v1/sessions/"
	if w := request("GET", base+"capabilities", "", 200); !strings.Contains(w.Body.String(), `"pinnedSideChatOrder":true`) {
		t.Fatal("pin order capability missing")
	}
	ids := make([]string, 4)
	for i := range ids {
		session, err := s.CreateSession(ctx, chatdata.SessionInput{Kind: chatdata.SessionSideChat})
		sqltest.Require(t, err)
		ids[i] = session.ID
		if i < 3 {
			// Seed the order of a database written by an earlier server.
			_, err := s.Pool.ExecContext(ctx, `UPDATE session_settings SET pinned_at=(strftime('%Y-%m-%d %H:%M:%f', 'now', (+?2) || ' hour') || '000000+00:00') WHERE session_id=?1`, session.ID, i)
			sqltest.Require(t, err)
		}
	}
	order := func(store *sqlite.Store, want ...string) {
		t.Helper()
		list, err := store.SessionsByView(ctx, chatdata.SessionSideChat, false)
		sqltest.Require(t, err)
		var got []string
		for _, item := range list {
			if item.Pinned && slices.Contains(ids, item.ID) {
				got = append(got, item.ID)
			}
		}
		if !slices.Equal(got, want) {
			t.Fatalf("pinned order = %v, want %v", got, want)
		}
	}
	order(s, ids[2], ids[1], ids[0])
	var revision int64
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, "SELECT COALESCE(MAX(revision),0) FROM session_inventory_events").Scan(&revision))
	move := func(id, body string, want int) {
		t.Helper()
		request("PATCH", base+id+"/pin-position", body, want)
	}
	move(ids[0], fmt.Sprintf(`{"beforeChatId":%q}`, ids[2]), 204)
	move(ids[0], fmt.Sprintf(`{"beforeChatId":%q}`, ids[2]), 204)
	move(ids[0], fmt.Sprintf(`{"afterChatId":%q}`, ids[1]), 204)
	move(ids[2], fmt.Sprintf(`{"beforeChatId":%q,"afterChatId":%q}`, ids[0], ids[1]), 400)
	move(ids[2], fmt.Sprintf(`{"afterChatId":%q}`, ids[2]), 400)
	move(ids[2], fmt.Sprintf(`{"beforeChatId":%q}`, ids[3]), 409)
	move(ids[3], fmt.Sprintf(`{"beforeChatId":%q}`, ids[2]), 409)
	order(s, ids[2], ids[1], ids[0])
	events, err := s.SessionInventoryEvents(ctx, revision)
	sqltest.Require(t, err)
	if len(events) != 2 || events[0].Operation != "pin_reordered" || events[1].Operation != "pin_reordered" ||
		events[0].SessionID != ids[0] || events[1].SessionID != ids[0] {
		t.Fatalf("real moves should emit one inventory event each: %+v", events)
	}
	move(ids[1], fmt.Sprintf(`{"afterChatId":%q}`, ids[0]), 204)
	peer, err := sqlite.Open(ctx, os.Getenv("SPROUT_TEST_DATABASE_PATH"), policies.New())
	sqltest.Require(t, err)
	defer peer.Close()
	order(peer, ids[2], ids[0], ids[1])

	// Even an older binary writes only pinned_at when unpinning or pinning.
	_, err = s.Pool.ExecContext(ctx, "UPDATE session_settings SET pinned_at=NULL WHERE session_id=?1", ids[1])
	sqltest.Require(t, err)
	request("PATCH", base+ids[1], `{"pinned":true}`, 200)
	order(peer, ids[1], ids[2], ids[0])
	request("PATCH", base+ids[0], `{"archived":true}`, 200)
	move(ids[2], fmt.Sprintf(`{"afterChatId":%q}`, ids[0]), 409)
	order(peer, ids[1], ids[2])
}

func TestSideChatFirstMessageAndLifecycle(t *testing.T) {
	s, ctx := sqltest.Database(t)
	var initialRevision int64
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT COALESCE(MAX(revision),0) FROM session_inventory_events`).Scan(&initialRevision))
	api := server.New(s, server.Config{Models: []string{"fixture"}})
	request := func(method, path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "http://localhost"+path, bytes.NewBufferString(body)).WithContext(ctx)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		api.ServeHTTP(w, r)
		return w
	}
	check := func(method, path, body string, want int, dst any) {
		t.Helper()
		w := request(method, path, body)
		if w.Code != want {
			t.Fatalf("%s %s: got %d, want %d: %s", method, path, w.Code, want, w.Body.String())
		}
		if dst != nil {
			sqltest.Require(t, json.Unmarshal(w.Body.Bytes(), dst))
		}
	}
	chat, err := s.CreateSession(ctx, chatdata.SessionInput{Kind: chatdata.SessionChat})
	sqltest.Require(t, err)
	id, reqID := recorderr.NewID(), recorderr.NewID()
	sessionURL := "/api/v1/sessions/" + id
	var sessions []chatdata.Session
	check("GET", "/api/v1/sessions?kind=side_chat", "", 200, &sessions)
	if slices.ContainsFunc(sessions, func(session chatdata.Session) bool { return session.ID == id }) {
		t.Fatal("an unopened draft appeared in the sidebar")
	}
	check("POST", sessionURL+"/first-message", fmt.Sprintf(`{"requestId":%q,"text":" "}`, reqID), 400, nil)
	check("POST", sessionURL+"/first-message", fmt.Sprintf(`{"requestId":%q,"text":"hello","mode":"fork","sourceSessionId":"missing"}`, reqID), 404, nil)
	body := fmt.Sprintf(`{"requestId":%q,"text":"  A reading list  for Fridays\nPlease."}`, reqID)
	var group sync.WaitGroup
	answers := make(chan *httptest.ResponseRecorder, 2)
	for range 2 {
		group.Go(func() { answers <- request("POST", sessionURL+"/first-message", body) })
	}
	group.Wait()
	close(answers)
	var first workdata.SessionFirstMessage
	for w := range answers {
		if w.Code != http.StatusAccepted {
			t.Fatalf("concurrent first submission failed: %d %s", w.Code, w.Body.String())
		}
		sqltest.Require(t, json.Unmarshal(w.Body.Bytes(), &first))
		if first.Work.ID != reqID || first.Session.ID != id || first.Session.CreatedAt.IsZero() ||
			first.Session.Title != "A reading list for Fridays Please." || first.Session.Kind != chatdata.SessionSideChat {
			t.Fatalf("wrong first message response: %+v", first)
		}
	}
	check("POST", sessionURL+"/first-message", fmt.Sprintf(`{"requestId":%q,"text":"modified"}`, reqID), 409, nil)
	check("POST", sessionURL+"/first-message", `{"requestId":"different","text":"changed"}`, 409, nil)
	var messages []chatdata.Message
	check("GET", sessionURL+"/messages", "", 200, &messages)
	if len(messages) != 1 || messages[0].Text != "  A reading list  for Fridays\nPlease." || messages[0].Role != "user" {
		t.Fatalf("wrong transcript: %+v", messages)
	}
	check("PATCH", sessionURL, `{"archived":true}`, 409, nil)

	check("PATCH", "/api/v1/sessions/"+chat.ID, `{"pinned":true}`, 404, nil)
	check("DELETE", "/api/v1/sessions/"+chat.ID, "", 404, nil)
	check("PATCH", sessionURL, `{"title":"x","pinned":true}`, 400, nil)

	// The first work has finished by the time a model title is eligible.
	_, err = s.Pool.ExecContext(ctx, "UPDATE work_items SET status='completed' WHERE work_id=?1", reqID)
	sqltest.Require(t, err)
	pending, err := s.SideChatNeedsTitle(ctx, first.Work)
	sqltest.Require(t, err)
	if !pending {
		t.Fatal("successful first round was not eligible for a model title")
	}
	var updated chatdata.Session
	check("PATCH", sessionURL, `{"title":"  Friday   reading  "}`, 200, &updated)
	if updated.Title != "Friday reading" {
		t.Fatalf("title normalization: %+v", updated)
	}
	sqltest.Require(t, s.GiveSideChatModelTitle(ctx, first.Work, "Late model title"))
	check("PATCH", sessionURL, `{"pinned":true}`, 200, &updated)
	if !updated.Pinned || updated.Title != "Friday reading" {
		t.Fatalf("pin or manual-title protection: %+v", updated)
	}
	check("GET", "/api/v1/sessions?kind=side_chat", "", 200, &sessions)
	if len(sessions) == 0 || sessions[0].ID != id {
		t.Fatal("pinned side chat should rank first")
	}
	check("PATCH", sessionURL, `{"archived":true}`, 200, &updated)
	if !updated.Archived || updated.Pinned || !updated.CreatedAt.Equal(first.Session.CreatedAt) {
		t.Fatalf("archive state: %+v", updated)
	}
	check("GET", "/api/v1/sessions?view=archived&kind=side_chat", "", 200, &sessions)
	if !slices.ContainsFunc(sessions, func(session chatdata.Session) bool { return session.ID == id && session.Archived }) {
		t.Fatal("archived side chat not found")
	}
	check("GET", sessionURL+"/messages", "", 200, &messages)
	if len(messages) != 1 {
		t.Fatal("archiving lost the transcript")
	}
	check("POST", sessionURL+"/messages", `{"text":"yet another message"}`, 404, nil)
	check("PATCH", sessionURL, `{"archived":false}`, 200, &updated)
	if updated.Archived || updated.Pinned {
		t.Fatalf("restoring should not re-pin: %+v", updated)
	}
	var replay workdata.SessionFirstMessage
	check("POST", sessionURL+"/first-message", body, 202, &replay)
	if replay.Work.ID != first.Work.ID || replay.Session.Title != updated.Title {
		t.Fatalf("first message retry after mutation: %+v", replay)
	}
	events, err := s.SessionInventoryEvents(ctx, initialRevision)
	sqltest.Require(t, err)
	var changes []string
	var restored int64
	for _, event := range events {
		if event.SessionID == id {
			changes = append(changes, event.Operation)
			restored = event.Revision
		}
	}
	if !slices.Equal(changes, []string{"created", "renamed", "pinned", "archived", "restored"}) {
		t.Fatalf("unexpected inventory changes: %v", changes)
	}

	check("DELETE", sessionURL, "", 204, nil)
	check("DELETE", sessionURL, "", 204, nil)
	check("POST", sessionURL+"/first-message", body, 409, nil)
	check("POST", "/api/v1/sessions", fmt.Sprintf(`{"id":%q,"kind":"side_chat"}`, id), 409, nil)
	check("GET", sessionURL+"/messages", "", 200, &messages)
	if len(messages) != 0 {
		t.Fatal("a deleted transcript remained readable")
	}
	var works int
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, "SELECT count(*) FROM work_items WHERE session_id=?1", id).Scan(&works))
	if works != 1 {
		t.Fatal("soft deletion lost work")
	}
	sqltest.VerifySessionEventReplay(t, api, restored, id, chatdata.SessionSideChat, "deleted")
}

func TestSideChatFirstMessageModelReplay(t *testing.T) {
	s, ctx := sqltest.Database(t)
	source, err := s.CreateSession(ctx, chatdata.SessionInput{Kind: chatdata.SessionApp})
	sqltest.Require(t, err)
	request := func(models []string, id, requestID, model string, want int) workdata.SessionFirstMessage {
		t.Helper()
		input := map[string]string{"requestId": requestID, "text": "Plan a reading session", "mode": "fork", "sourceSessionId": source.ID}
		if model != "" {
			input["model"] = model
		}
		body, err := json.Marshal(input)
		sqltest.Require(t, err)
		r := httptest.NewRequest(http.MethodPost, "http://localhost/api/v1/sessions/"+id+"/first-message", bytes.NewReader(body)).WithContext(ctx)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		server.New(s, server.Config{Models: models}).ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("default list %v, explicit model %q, status %d, want %d: %s", models, model, w.Code, want, w.Body.String())
		}
		var result workdata.SessionFirstMessage
		if want == http.StatusAccepted {
			sqltest.Require(t, json.Unmarshal(w.Body.Bytes(), &result))
		}
		return result
	}
	id, requestID := recorderr.NewID(), recorderr.NewID()
	first := request([]string{"model-a", "model-b"}, id, requestID, "", http.StatusAccepted)
	defer func() { _ = s.CancelWork(ctx, first.Work.ID) }()
	if first.Work.Model != "model-a" {
		t.Fatalf("initial model: %q", first.Work.Model)
	}
	for _, models := range [][]string{{"model-b", "model-a"}, {"model-b"}, nil} {
		replay := request(models, id, requestID, "", http.StatusAccepted)
		if replay.Work.ID != first.Work.ID || replay.Work.Model != "model-a" || replay.Session.SourceSessionID != source.ID {
			t.Fatalf("replay changed the first submission or source: %+v", replay)
		}
	}
	request([]string{"model-b", "model-a"}, id, requestID, "model-a", http.StatusAccepted)
	request([]string{"model-b"}, id, requestID, "model-b", http.StatusConflict)
	request([]string{"model-b"}, id, requestID, "unknown", http.StatusBadRequest)
	request(nil, id, requestID, "model-a", http.StatusAccepted)
	request(nil, id, requestID, "model-b", http.StatusConflict)
	for _, explicit := range []string{"", "model-a"} {
		absent := recorderr.NewID()
		request(nil, absent, recorderr.NewID(), explicit, http.StatusServiceUnavailable)
		if _, err := transaction.ScanSession(s.Pool.QueryRowContext(ctx, transaction.SessionByID, absent)); !errors.Is(transaction.Missing(err), recorderr.ErrNotFound) {
			t.Fatalf("unavailable model left a partially saved draft: %v", err)
		}
	}
	newDraft := request([]string{"model-b", "model-a"}, recorderr.NewID(), recorderr.NewID(), "", http.StatusAccepted)
	defer func() { _ = s.CancelWork(ctx, newDraft.Work.ID) }()
	if newDraft.Work.Model != "model-b" {
		t.Fatalf("new draft did not use the current default: %+v", newDraft.Work)
	}
	works, err := s.Work(ctx, id)
	sqltest.Require(t, err)
	if len(works) != 1 {
		t.Fatalf("model replay created additional work: %v", works)
	}
	messages, err := s.Messages(ctx, id, 10)
	sqltest.Require(t, err)
	if len(messages) != 1 || messages[0].Role != "user" {
		t.Fatalf("model replay duplicated the first message: %v", messages)
	}
}

func TestSideChatDeleteIsScoped(t *testing.T) {
	s, ctx := sqltest.Database(t)
	primary := sqltest.TaskMovePrimary(t, s)
	source, err := s.CreateSession(ctx, chatdata.SessionInput{Kind: chatdata.SessionApp})
	sqltest.Require(t, err)
	owned, err := s.CreateSession(ctx, chatdata.SessionInput{Kind: chatdata.SessionSideChat, Mode: chatdata.SessionFork, SourceSessionID: source.ID})
	sqltest.Require(t, err)
	task, err := s.CreateTask(ctx, schedulesdata.Task{ID: recorderr.NewID(), SessionID: owned.ID, Text: "private reminder", Due: time.Now().Add(time.Hour)})
	sqltest.Require(t, err)
	privateSignal, otherSignal := recorderr.NewID(), recorderr.NewID()
	sqltest.Require(t, s.Signal(ctx, workdata.Signal{ID: privateSignal, SessionID: owned.ID, Text: "private event"}))
	sqltest.Require(t, s.Signal(ctx, workdata.Signal{ID: otherSignal, SessionID: source.ID, Text: "preserved event"}))
	sqltest.Require(t, s.DeleteSession(ctx, owned.ID))
	var ownTasks, ownDeliveries, otherDelivery int
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT
		(SELECT count(*) FROM job_inputs WHERE session_id=?1 AND status<>'cancelled'),
		(SELECT count(*) FROM deliveries WHERE delivery_id=?2 AND status='pending'),
		(SELECT count(*) FROM deliveries WHERE delivery_id=?3)`,
		owned.ID, "event:"+owned.ID+":"+privateSignal, "event:"+source.ID+":"+otherSignal).
		Scan(&ownTasks, &ownDeliveries, &otherDelivery))
	if ownTasks != 0 || ownDeliveries != 0 || otherDelivery != 1 {
		t.Fatalf("delete scope: tasks=%d deliveries=%d unrelated=%d", ownTasks, ownDeliveries, otherDelivery)
	}
	_, err = s.Task(ctx, primary.ID, task.ID)
	if !errors.Is(err, recorderr.ErrNotFound) {
		t.Fatal("deleted task moved to primary", err)
	}
}
