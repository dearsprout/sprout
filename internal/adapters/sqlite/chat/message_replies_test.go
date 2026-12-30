package chat_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	sqlite "github.com/dearsprout/sprout/internal/adapters/sqlite"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	"github.com/dearsprout/sprout/internal/bootstrap/policies"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	feeddata "github.com/dearsprout/sprout/internal/features/feed/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	server "github.com/dearsprout/sprout/internal/transport/http"
)

func TestMessageRepliesKeepBodyAndScope(t *testing.T) {
	store, ctx := sqltest.Database(t)
	origin, err := store.CreateSession(ctx, chatdata.SessionInput{Kind: chatdata.SessionApp, Title: "引用的来源应用"})
	sqltest.Require(t, err)
	foreign, err := store.CreateSession(ctx, chatdata.SessionInput{Kind: chatdata.SessionSideChat, Title: "另一会话"})
	sqltest.Require(t, err)
	seed := func(sessionID, text, role string) string {
		t.Helper()
		id := recorderr.NewID()
		sqltest.Require(t, store.Write(ctx, func(tx *common.Tx) error {
			return transaction.AppendEventAt(ctx, tx, sessionID, "", "message.created", text, role, nil, id, time.Now())
		}))
		return id
	}
	const quoted = "你选哪个？\n1. 保留原稿\n2. 重新开始"
	source := seed(origin.ID, quoted, "assistant")
	fork, err := store.CreateSession(ctx, chatdata.SessionInput{Kind: chatdata.SessionSideChat, Mode: chatdata.SessionFork,
		Title: "可见前缀", SourceSessionID: origin.ID, SourceMessageID: source})
	sqltest.Require(t, err)
	afterFork := seed(origin.ID, "后来才写入主聊", "user")
	foreignSource := seed(foreign.ID, "这条消息只在另一会话", "assistant")
	postID := recorderr.NewID()
	_, err = store.Pool.ExecContext(ctx, `INSERT INTO feed_posts(post_id,origin,title,body) VALUES(?1,'intro','夹具动态','动态原文')`, postID)
	sqltest.Require(t, err)
	handler := server.New(store, server.Config{Models: []string{"scope-fixture"}})
	request := func(method, path string, data any, status int, out any) {
		t.Helper()
		var payload []byte
		if data != nil {
			var err error
			payload, err = json.Marshal(data)
			sqltest.Require(t, err)
		}
		response := sqltest.ReadingRequest(ctx, handler, method, path, string(payload))
		if response.Code != status {
			t.Fatalf("%s %s returned %d, want %d: %s", method, path, response.Code, status, response.Body)
		}
		if out != nil {
			sqltest.Require(t, json.Unmarshal(response.Body.Bytes(), out))
		}
	}
	var capabilities struct{ MessageReplies bool }
	request(http.MethodGet, "/api/v1/sessions/capabilities", nil, 200, &capabilities)
	if !capabilities.MessageReplies {
		t.Fatal("the service did not announce message replies")
	}
	path := func(sessionID string) string { return "/api/v1/sessions/" + sessionID + "/messages" }
	const body = "1"
	reply := map[string]any{"id": recorderr.NewID(), "text": body, "model": "scope-fixture", "replyTo": chatdata.ReplyInput{MessageID: source}, "feedPostId": postID}
	var accepted, repeated workdata.Work
	request(http.MethodPost, path(fork.ID), reply, 202, &accepted)
	request(http.MethodPost, path(fork.ID), reply, 202, &repeated)
	if accepted.ID != repeated.ID || accepted.Text != body || accepted.ReplyTo.MessageID != source {
		t.Fatalf("reply replay changed submission: %+v, %+v", accepted, repeated)
	}
	reply["text"] = "另一段正文"
	request(http.MethodPost, path(fork.ID), reply, 409, nil)
	reply["text"] = body
	reply["replyTo"] = chatdata.ReplyInput{MessageID: afterFork}
	request(http.MethodPost, path(fork.ID), reply, 409, nil)

	// Even the invisible-source cases pass through admission's transaction.
	// Check that none leave behind an ID, not just that history lacks a message.
	assertNoAdmission := func(id string) {
		t.Helper()
		var persisted int
		sqltest.Require(t, store.Pool.QueryRowContext(ctx, `SELECT
			(SELECT count(*) FROM work_items WHERE work_id=?1) +
			(SELECT count(*) FROM work_executions WHERE work_id=?1)`, id).Scan(&persisted))
		if persisted != 0 {
			t.Fatalf("rejected submission %q persisted %d admission rows", id, persisted)
		}
	}
	reply["id"] = recorderr.NewID()
	var rejection struct{ Error, Code string }
	request(http.MethodPost, path(fork.ID), reply, 404, &rejection)
	if rejection.Error == "" || rejection.Code != "reply_source_not_found" {
		t.Fatalf("source rejection was not distinguishable: %+v", rejection)
	}
	assertNoAdmission(reply["id"].(string))
	reply["id"] = recorderr.NewID()
	reply["replyTo"] = chatdata.ReplyInput{MessageID: foreignSource}
	request(http.MethodPost, path(fork.ID), reply, 404, nil)
	assertNoAdmission(reply["id"].(string))
	reply["id"] = recorderr.NewID()
	reply["replyTo"] = chatdata.ReplyInput{MessageID: "\u0000"}
	request(http.MethodPost, path(fork.ID), reply, 400, nil)
	assertNoAdmission(reply["id"].(string))
	reply["id"] = recorderr.NewID()
	reply["replyTo"] = chatdata.ReplyInput{MessageID: recorderr.NewID()}
	request(http.MethodPost, path(fork.ID), reply, 404, nil)
	assertNoAdmission(reply["id"].(string))

	// Recreate both the store and API to read committed database state.
	coldStore, err := sqlite.Open(ctx, os.Getenv("SPROUT_TEST_DATABASE_PATH"), policies.New())
	sqltest.Require(t, err)
	defer coldStore.Close()
	handler = server.New(coldStore, server.Config{Models: []string{"scope-fixture"}})
	reply["id"], reply["replyTo"] = accepted.ID, chatdata.ReplyInput{MessageID: source}
	request(http.MethodPost, path(fork.ID), reply, 202, &repeated)
	if accepted.ID != repeated.ID || accepted.Text != repeated.Text || repeated.ReplyTo.MessageID != source {
		t.Fatalf("cold replay did not return the accepted work: %+v, %+v", accepted, repeated)
	}
	var history []chatdata.Message
	request(http.MethodGet, path(fork.ID), nil, 200, &history)
	if len(history) != 2 || history[0].ID != source || history[0].Text != quoted || history[1].Text != body {
		t.Fatalf("inherited transcript or submitted body changed: %+v", history)
	}
	want := &chatdata.ReplyTo{ReplyInput: chatdata.ReplyInput{MessageID: source}, Title: "助理的消息", Summary: "你选哪个？ 1. 保留原稿 2. 重新开始"}
	post, err := store.FeedPost(ctx, postID)
	sqltest.Require(t, err)
	snapshot := feeddata.Reference(post)
	projected := snapshot
	projected.IconName = post.Icon
	refs := history[1].Cards
	if len(refs) != 1 || refs[0] != projected || !reflect.DeepEqual(history[1].ReplyTo, want) {
		t.Fatalf("expected independent feed and message references: %+v", refs)
	}
	events, err := coldStore.Events(ctx, fork.ID, 0, 100)
	sqltest.Require(t, err)
	var visible int
	for _, event := range events {
		if event.Type != "message.created" || sqltest.EventMessage(t, event).Role != "user" {
			continue
		}
		visible++
		var data chatdata.Message
		sqltest.Require(t, json.Unmarshal(event.Data, &data))
		if data.Text != body || data.ID != history[1].ID || !reflect.DeepEqual(data.Cards, []chatdata.Card{snapshot}) || !reflect.DeepEqual(data.ReplyTo, want) {
			t.Fatalf("stored event disagrees with reference snapshots: %+v, %+v", event, data)
		}
	}
	if visible != 1 || post.Discussions != 1 {
		t.Fatalf("replay or rejected submission changed history or feed discussion: %d, %+v", visible, post)
	}
	sqltest.ReadMessageReplySSE(t, ctx, handler, fork.ID, history[1])
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Messages []struct{ Role, Content string }
		}
		if err := sqltest.DecodeModelFixture(r.Body, &request); err != nil || len(request.Messages) == 0 {
			http.Error(w, "invalid body", 400)
			return
		}
		last := request.Messages[len(request.Messages)-1]
		if last.Role != "user" || !strings.HasPrefix(last.Content, "1\n\n") ||
			!strings.Contains(last.Content, `"messageId":"`+source+`"`) ||
			!strings.Contains(last.Content, `你选哪个？\n1. 保留原稿\n2. 重新开始`) ||
			!strings.Contains(last.Content, "Referenced Feed post") || strings.Contains(last.Content, "后来才写入主聊") {
			t.Errorf("unexpected reply context: %+v", last)
			http.Error(w, "missing source", 400)
			return
		}
		sqltest.WriteDynamicTaskModelResult(w, "收到，保留原稿。")
	}))
	t.Cleanup(model.Close)
	sqltest.StartDynamicTaskWorker(t, ctx, store, model.URL)
	for deadline := time.Now().Add(8 * time.Second); time.Now().Before(deadline); {
		history, err = store.Messages(ctx, fork.ID, 10)
		sqltest.Require(t, err)
		if len(history) == 3 && history[2].Text == "收到，保留原稿。" {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("reply did not complete with the original message as context: %+v", history)
}
