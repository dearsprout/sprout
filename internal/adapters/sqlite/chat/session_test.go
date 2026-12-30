package chat_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	server "github.com/dearsprout/sprout/internal/transport/http"
)

func TestSessionClassificationAndForkHistory(t *testing.T) {
	s, ctx := sqltest.Database(t)
	api := server.New(s, server.Config{})
	request := func(method, path string, body any, wantStatus int, response any) {
		t.Helper()
		payload, err := json.Marshal(body)
		sqltest.Require(t, err)
		r := httptest.NewRequest(method, "http://localhost"+path, bytes.NewReader(payload)).WithContext(ctx)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		api.ServeHTTP(w, r)
		if w.Code != wantStatus {
			t.Fatalf("%s %s got status %d, want %d: %s", method, path, w.Code, wantStatus, w.Body.String())
		}
		if response != nil {
			sqltest.Require(t, json.Unmarshal(w.Body.Bytes(), response))
		}
	}
	const sessions = "/api/v1/sessions"
	create := func(input chatdata.SessionInput) chatdata.Session {
		t.Helper()
		var got chatdata.Session
		request(http.MethodPost, sessions, input, http.StatusCreated, &got)
		return got
	}
	chat := create(chatdata.SessionInput{})
	app := create(chatdata.SessionInput{Kind: chatdata.SessionApp})
	fresh := create(chatdata.SessionInput{Kind: chatdata.SessionSideChat})
	if chat.Kind != chatdata.SessionChat || chat.Mode != "" || app.Kind != chatdata.SessionApp || app.Mode != "" ||
		fresh.Kind != chatdata.SessionSideChat || fresh.Mode != chatdata.SessionFresh || fresh.SourceSessionID != "" {
		t.Fatalf("unexpected session classes: chat=%+v app=%+v fresh=%+v", chat, app, fresh)
	}
	for kind, ids := range map[chatdata.SessionKind][]string{
		chatdata.SessionChat: {chat.ID}, chatdata.SessionApp: {app.ID}, chatdata.SessionSideChat: {fresh.ID},
	} {
		var listed []chatdata.Session
		request(http.MethodGet, sessions+"?kind="+string(kind), nil, http.StatusOK, &listed)
		for _, session := range listed {
			if session.Kind != kind {
				t.Fatalf("%s list included another kind: %+v", kind, session)
			}
		}
		for _, id := range ids {
			if !slices.ContainsFunc(listed, func(item chatdata.Session) bool { return item.ID == id }) {
				t.Fatalf("%s list omitted %s", kind, id)
			}
		}
	}
	request(http.MethodGet, sessions+"?kind=unknown", nil, http.StatusBadRequest, nil)

	putMessage := func(sessionID, role, body string) string {
		t.Helper()
		id := recorderr.NewID()
		sqltest.Require(t, s.Write(ctx, func(tx *common.Tx) error {
			return transaction.AppendEventAt(ctx, tx, sessionID, "", "message.created", body, role, nil, id, time.Now().Add(-time.Second))
		}))
		return id
	}
	first := putMessage(app.ID, "user", "first question")
	second := putMessage(app.ID, "assistant", "first reply")
	explicit := chatdata.SessionInput{
		ID: recorderr.NewID(), Kind: chatdata.SessionSideChat, Mode: chatdata.SessionFork,
		SourceSessionID: app.ID, SourceMessageID: first,
	}
	pinned := create(explicit)
	latestInput := explicit
	latestInput.ID, latestInput.SourceMessageID = recorderr.NewID(), ""
	latest := create(latestInput)
	empty := create(chatdata.SessionInput{Kind: chatdata.SessionSideChat, Mode: chatdata.SessionFork, SourceSessionID: chat.ID})
	if pinned.SourceSessionID != app.ID || pinned.SourceMessageID != first || pinned.Mode != chatdata.SessionFork ||
		latest.SourceMessageID != second || empty.SourceMessageID != "" || empty.Mode != chatdata.SessionFork {
		t.Fatalf("incorrect fork metadata: pinned=%+v latest=%+v empty=%+v", pinned, latest, empty)
	}
	third := putMessage(app.ID, "user", "after the fork")
	other := putMessage(chat.ID, "user", "another source")
	own := putMessage(pinned.ID, "assistant", "side chat reply")
	if retry := create(latestInput); retry.ID != latest.ID || retry.SourceMessageID != second {
		t.Fatalf("retry changed fixed prefix: %+v", retry)
	}
	for _, tc := range []struct {
		body chatdata.SessionInput
		code int
	}{
		{chatdata.SessionInput{ID: pinned.ID, Kind: chatdata.SessionApp}, http.StatusConflict},
		{chatdata.SessionInput{ID: pinned.ID, Kind: chatdata.SessionSideChat}, http.StatusConflict},
		{chatdata.SessionInput{ID: pinned.ID, Kind: chatdata.SessionSideChat, Mode: chatdata.SessionFork, SourceSessionID: app.ID, SourceMessageID: second}, http.StatusConflict},
		{chatdata.SessionInput{Kind: chatdata.SessionSideChat, Mode: chatdata.SessionFork, SourceSessionID: recorderr.NewID()}, http.StatusNotFound},
		{chatdata.SessionInput{Kind: chatdata.SessionSideChat, Mode: chatdata.SessionFork, SourceSessionID: app.ID, SourceMessageID: other}, http.StatusNotFound},
		{chatdata.SessionInput{Kind: chatdata.SessionSideChat, Mode: chatdata.SessionFork}, http.StatusBadRequest},
		{chatdata.SessionInput{Kind: chatdata.SessionSideChat, Mode: chatdata.SessionFork, SourceSessionID: fresh.ID}, http.StatusBadRequest},
		{chatdata.SessionInput{Kind: chatdata.SessionSideChat, SourceSessionID: chat.ID}, http.StatusBadRequest},
		{chatdata.SessionInput{Kind: chatdata.SessionChat, Mode: chatdata.SessionFresh}, http.StatusBadRequest},
	} {
		request(http.MethodPost, sessions, tc.body, tc.code, nil)
	}

	var reconnected []chatdata.Session
	request(http.MethodGet, sessions, nil, http.StatusOK, &reconnected)
	if !slices.ContainsFunc(reconnected, func(item chatdata.Session) bool {
		return item.ID == latest.ID && item.Kind == chatdata.SessionSideChat && item.SourceMessageID == second
	}) {
		t.Fatalf("list did not restore fork metadata: %+v", reconnected)
	}
	for id, want := range map[string][]string{
		fresh.ID: {}, empty.ID: {}, pinned.ID: {first, own}, latest.ID: {first, second}, app.ID: {first, second, third},
	} {
		var messages []chatdata.Message
		request(http.MethodGet, sessions+"/"+id+"/messages", nil, http.StatusOK, &messages)
		requireMessageIDs(t, messages, want)
	}
	events, err := s.Events(ctx, pinned.ID, 0, 100)
	sqltest.Require(t, err)
	if len(events) != 1 || sqltest.EventMessage(t, events[0]).Text != "side chat reply" {
		t.Fatalf("fork stream included source events: %+v", events)
	}
	work, err := s.Submit(ctx, workdata.Submission{SessionID: pinned.ID, Text: "continue the fork"})
	sqltest.Require(t, err)
	defer func() { sqltest.Require(t, s.CancelWork(ctx, work.ID)) }()
	history, err := s.HistoryForWork(ctx, work, 100)
	sqltest.Require(t, err)
	requireMessageIDs(t, history, []string{first, own})
	history, err = s.HistoryForWork(ctx, work, 1)
	sqltest.Require(t, err)
	requireMessageIDs(t, history, []string{own})
}

func TestSideChatForkKeepsInheritedRequestsAsContext(t *testing.T) {
	s, ctx := sqltest.Database(t)
	source, err := s.CreateSession(ctx, chatdata.SessionInput{})
	sqltest.Require(t, err)
	var submitted []string
	defer func() {
		for _, id := range submitted {
			sqltest.Require(t, s.CancelWork(ctx, id))
		}
	}()
	submit := func(sessionID, text string) workdata.Work {
		t.Helper()
		work, err := s.Submit(ctx, workdata.Submission{SessionID: sessionID, Text: text})
		sqltest.Require(t, err)
		submitted = append(submitted, work.ID)
		return work
	}
	cancelled := submit(source.ID, "change my reminder")
	sqltest.Require(t, s.CancelWork(ctx, cancelled.ID))
	queued := submit(source.ID, "edit my notes")

	fork, err := s.CreateSession(ctx, chatdata.SessionInput{
		Kind: chatdata.SessionSideChat, Mode: chatdata.SessionFork, SourceSessionID: source.ID,
	})
	sqltest.Require(t, err)
	forkWork := submit(fork.ID, "new topic")
	history, err := s.HistoryForWork(ctx, forkWork, 100)
	sqltest.Require(t, err)
	if len(history) != 2 ||
		history[0].Text != cancelled.Text || history[0].TurnState != "forked_context" ||
		history[1].Text != queued.Text || history[1].TurnState != "forked_context" {
		t.Fatalf("fork model history = %+v", history)
	}

	messages, err := s.Messages(ctx, fork.ID, 100)
	sqltest.Require(t, err)
	if len(messages) != 3 ||
		messages[0].Text != cancelled.Text || messages[0].TurnState != "" ||
		messages[1].Text != queued.Text || messages[1].TurnState != "" ||
		messages[2].Text != forkWork.Text {
		t.Fatalf("fork visible transcript = %+v", messages)
	}
	sourceWork := submit(source.ID, "other topic")
	history, err = s.HistoryForWork(ctx, sourceWork, 100)
	sqltest.Require(t, err)
	if len(history) != 1 || history[0].Text != cancelled.Text || history[0].TurnState != "cancelled" {
		t.Fatalf("source model history = %+v", history)
	}
}

func requireMessageIDs(t *testing.T, messages []chatdata.Message, want []string) {
	t.Helper()
	var got []string
	for _, message := range messages {
		got = append(got, message.ID)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("messages = %+v, want IDs %q", messages, want)
	}
}
