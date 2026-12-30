package chat_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	memorydata "github.com/dearsprout/sprout/internal/features/memory/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	server "github.com/dearsprout/sprout/internal/transport/http"
)

func TestMessageActionsReactDeleteAndSearch(t *testing.T) {
	store, ctx := sqltest.Database(t)
	chat, err := store.CreateSession(ctx, chatdata.SessionInput{Kind: chatdata.SessionApp, Title: "跑步计划"})
	sqltest.Require(t, err)
	other, err := store.CreateSession(ctx, chatdata.SessionInput{Kind: chatdata.SessionApp, Title: "阅读应用"})
	sqltest.Require(t, err)
	seed := func(sessionID, text, role string) string {
		t.Helper()
		id := recorderr.NewID()
		sqltest.Require(t, store.Write(ctx, func(tx *common.Tx) error {
			return transaction.AppendEventAt(ctx, tx, sessionID, "", "message.created", text, role, nil, id, time.Now())
		}))
		return id
	}
	question := seed(chat.ID, "这周想跑三次 5 公里，周末加一次长距离", "user")
	answer := seed(chat.ID, "好的，我把 5 公里安排在周二、周四。", "assistant")
	foreign := seed(other.ID, "书单里有一本讲 5 公里训练的书", "assistant")
	fork, err := store.CreateSession(ctx, chatdata.SessionInput{Kind: chatdata.SessionSideChat, Mode: chatdata.SessionFork,
		Title: "分叉", SourceSessionID: chat.ID, SourceMessageID: answer})
	sqltest.Require(t, err)

	handler := server.New(store, server.Config{Models: []string{"actions-fixture"}})
	request := func(method, path string, data any, status int, out any) {
		t.Helper()
		var payload []byte
		if data != nil {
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
	var capabilities struct{ MessageActions bool }
	request(http.MethodGet, "/api/v1/sessions/capabilities", nil, 200, &capabilities)
	if !capabilities.MessageActions {
		t.Fatal("the service did not announce message actions")
	}
	messages := func(sessionID string) map[string]chatdata.Message {
		t.Helper()
		var list []chatdata.Message
		request(http.MethodGet, "/api/v1/sessions/"+sessionID+"/messages", nil, 200, &list)
		out := map[string]chatdata.Message{}
		for _, m := range list {
			out[m.ID] = m
		}
		return out
	}
	reaction := "/api/v1/sessions/" + chat.ID + "/messages/" + answer + "/reaction"

	var reacted struct{ Reactions []chatdata.MessageReaction }
	request(http.MethodPut, reaction, map[string]string{"emoji": "👍"}, 200, &reacted)
	request(http.MethodPut, reaction, map[string]string{"emoji": "🔥"}, 200, &reacted)
	if len(reacted.Reactions) != 1 || reacted.Reactions[0] != (chatdata.MessageReaction{Actor: "user", Emoji: "🔥"}) {
		t.Fatalf("replacing the reaction returned %+v", reacted.Reactions)
	}
	if got := messages(chat.ID)[answer].Reactions; len(got) != 1 || got[0].Emoji != "🔥" {
		t.Fatalf("history reactions: %+v", got)
	}
	if got := messages(fork.ID)[answer].Reactions; len(got) != 0 {
		t.Fatalf("a fork must not show the source session's reactions: %+v", got)
	}
	request(http.MethodPut, "/api/v1/sessions/"+fork.ID+"/messages/"+answer+"/reaction", map[string]string{"emoji": "👍"}, 404, nil)
	forkAnswer := seed(fork.ID, "这条回复只属于旁聊。", "assistant")
	var provenance []struct {
		ID        string
		Inherited *bool
	}
	request(http.MethodGet, "/api/v1/sessions/"+fork.ID+"/messages?limit=1", nil, 200, &provenance)
	if len(provenance) != 1 || provenance[0].ID != forkAnswer || provenance[0].Inherited == nil || *provenance[0].Inherited {
		t.Fatalf("new fork message must state its origin even when the anchor is outside the window: %+v", provenance)
	}
	request(http.MethodGet, "/api/v1/sessions/"+fork.ID+"/messages?around="+answer+"&limit=1", nil, 200, &provenance)
	if len(provenance) != 1 || provenance[0].ID != answer || provenance[0].Inherited == nil || !*provenance[0].Inherited {
		t.Fatalf("the inherited anchor had incorrect provenance: %+v", provenance)
	}
	request(http.MethodPut, "/api/v1/sessions/"+fork.ID+"/messages/"+forkAnswer+"/reaction",
		map[string]string{"emoji": "👍"}, 200, nil)
	request(http.MethodPut, reaction, map[string]string{"emoji": "a b"}, 400, nil)
	request(http.MethodPut, reaction, map[string]string{"emoji": "\u0000"}, 400, nil)
	request(http.MethodPut, reaction, map[string]string{"emoji": ""}, 200, &reacted)
	if len(reacted.Reactions) != 0 {
		t.Fatalf("clearing left %+v", reacted.Reactions)
	}

	request(http.MethodDelete, "/api/v1/sessions/"+chat.ID+"/messages/"+answer, nil, 400, nil)
	request(http.MethodDelete, "/api/v1/sessions/"+other.ID+"/messages/"+question, nil, 404, nil)
	request(http.MethodDelete, "/api/v1/sessions/"+chat.ID+"/messages/"+question, nil, 204, nil)
	request(http.MethodDelete, "/api/v1/sessions/"+chat.ID+"/messages/"+question, nil, 204, nil)
	deleted := messages(chat.ID)[question]
	if !deleted.Deleted || deleted.Text != "" {
		t.Fatalf("deleted message still shows text: %+v", deleted)
	}
	if !messages(fork.ID)[question].Deleted {
		t.Fatal("the fork prefix should also hide the deleted message")
	}
	for _, sid := range []string{chat.ID, fork.ID, other.ID} {
		events, err := store.Events(ctx, sid, 0, 100)
		sqltest.Require(t, err)
		count := 0
		for _, event := range events {
			if event.Type != "message.deleted" {
				continue
			}
			count++
			var data struct {
				MessageID string `json:"messageId"`
			}
			sqltest.Require(t, json.Unmarshal(event.Data, &data))
			if data.MessageID != question {
				t.Fatal("invalid deletion receipt")
			}
		}
		want := 1
		if sid == other.ID {
			want = 0
		}
		if count != want {
			t.Fatalf("deletion receipts for %s = %d, want %d", sid, count, want)
		}
	}
	request(http.MethodPut, "/api/v1/sessions/"+chat.ID+"/messages/"+question+"/reaction", map[string]string{"emoji": "👍"}, 404, nil)

	var hits []chatdata.MessageSearchHit
	request(http.MethodGet, "/api/v1/messages/search?q="+url.QueryEscape("5 公里"), nil, 200, &hits)
	if len(hits) != 2 || hits[0].MessageID != foreign || hits[1].MessageID != answer {
		t.Fatalf("search should return the two visible matches newest first, got %+v", hits)
	}
	if hits[1].SessionTitle != "跑步计划" || hits[1].SessionKind != chatdata.SessionApp || hits[1].Role != "assistant" {
		t.Fatalf("search hit lacks its source: %+v", hits[1])
	}
	request(http.MethodGet, "/api/v1/messages/search?q="+url.QueryEscape("%"), nil, 200, &hits)
	if len(hits) != 0 {
		t.Fatalf("wildcards must match literally, got %+v", hits)
	}
	request(http.MethodGet, "/api/v1/messages/search?q=", nil, 400, nil)
	request(http.MethodGet, "/api/v1/messages/search?q=%00", nil, 400, nil)

	own := seed(fork.ID, "分叉里自己写的话", "user")
	request(http.MethodPut, "/api/v1/sessions/"+fork.ID+"/messages/"+own+"/reaction", map[string]string{"emoji": "👍"}, 200, nil)
	request(http.MethodDelete, "/api/v1/sessions/"+fork.ID+"/messages/"+own, nil, 204, nil)
	sqltest.Require(t, store.DeleteSession(ctx, fork.ID))
	var left int
	sqltest.Require(t, store.Pool.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM message_reactions WHERE session_id=?1)
		+ (SELECT count(*) FROM messages JOIN session_events USING(event_seq) WHERE session_id=?1 AND deleted_at IS NOT NULL)`, fork.ID).Scan(&left))
	if left != 3 {
		t.Fatalf("deleting the side chat left %d message action rows", left)
	}
}

func TestMessageActionsDeleteRedactsReplayAndModelQuote(t *testing.T) {
	store, ctx := sqltest.Database(t)
	session, err := store.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	const removed = "这是一段待删除的测试正文"
	source, adjacent := recorderr.NewID(), recorderr.NewID()
	sqltest.Require(t, store.Write(ctx, func(tx *common.Tx) error {
		if err := transaction.AppendEventAt(ctx, tx, session.ID, "", "message.created", removed, "user", nil, source, time.Now()); err != nil {
			return err
		}
		return transaction.AppendEventAt(ctx, tx, session.ID, "", "message.created", "相邻历史保留", "assistant", nil, adjacent, time.Now())
	}))
	fork, err := store.CreateSession(ctx, chatdata.SessionInput{Kind: chatdata.SessionSideChat, Mode: chatdata.SessionFork, SourceSessionID: session.ID, SourceMessageID: adjacent, Title: "旁聊"})
	sqltest.Require(t, err)
	// Some inherited prefixes have a second session_events mapping.
	_, err = store.Pool.ExecContext(ctx, `INSERT OR IGNORE INTO session_events(session_id,event_seq) SELECT ?,event_seq FROM messages WHERE message_id=?`, fork.ID, source)
	sqltest.Require(t, err)
	work, err := store.Submit(ctx, workdata.Submission{SessionID: session.ID, Text: "已经接纳的引用", ReplyTo: &chatdata.ReplyInput{MessageID: source}})
	sqltest.Require(t, err)
	ref, body, err := store.MessageReplyContext(ctx, work)
	sqltest.Require(t, err)
	if body != removed || ref.Summary != removed {
		t.Fatal("the original quote was not available before deletion")
	}
	before, err := store.Events(ctx, session.ID, 0, 100)
	sqltest.Require(t, err)
	var deletedSeq int64
	for _, event := range before {
		if sqltest.EventMessage(t, event).ID == source && sqltest.EventMessage(t, event).Text == removed {
			deletedSeq = event.Seq
		}
	}
	if deletedSeq == 0 {
		t.Fatal("the original event was not replayable before deletion")
	}
	sqltest.Require(t, store.DeleteMessage(ctx, session.ID, source))
	hits, err := store.SearchMessages(ctx, removed, 20)
	sqltest.Require(t, err)
	if len(hits) != 0 {
		t.Fatal("inherited search exposed deleted message")
	}
	memory, err := store.MemoryMessages(ctx, memorydata.MemoryWindow{Session: session.ID})
	sqltest.Require(t, err)
	encoded, err := json.Marshal(memory)
	sqltest.Require(t, err)
	if strings.Contains(string(encoded), removed) || !strings.Contains(string(encoded), "相邻历史保留") {
		t.Fatalf("memory after deletion: %s", encoded)
	}
	ref, body, err = store.MessageReplyContext(ctx, work)
	sqltest.Require(t, err)
	if body != "" || ref.Summary != "" || ref.MessageID != source {
		t.Fatal("an already admitted reply returned deleted text or lost its identity")
	}
	if _, err := store.Submit(ctx, workdata.Submission{SessionID: session.ID, Text: "新的引用", ReplyTo: &chatdata.ReplyInput{MessageID: source}}); !errors.Is(err, chatdata.ErrReplySourceNotFound) {
		t.Fatalf("new work could still use the deleted source: %v", err)
	}
	if _, body, err := store.MessageReplyContext(ctx, work); err != nil || body != "" {
		t.Fatalf("repeating a quote read changed its result: %v", err)
	}
	replay, err := store.Events(ctx, session.ID, 0, 100)
	sqltest.Require(t, err)
	for _, event := range replay {
		if strings.Contains(string(event.Data), removed) {
			t.Fatalf("deleted body in %s", event.Type)
		}
	}
	events, err := store.Events(ctx, session.ID, deletedSeq-1, 2)
	sqltest.Require(t, err)
	if len(events) != 2 || events[0].Seq != deletedSeq || sqltest.EventMessage(t, events[0]).ID != source ||
		sqltest.EventMessage(t, events[0]).Text != "" || !sqltest.EventMessage(t, events[0]).Deleted || sqltest.EventMessage(t, events[1]).ID != adjacent || sqltest.EventMessage(t, events[1]).Text != "相邻历史保留" {
		t.Fatalf("deletion changed replay order or leaked content: %+v", events)
	}
	history, err := store.HistoryForWork(ctx, work, 100)
	sqltest.Require(t, err)
	if len(history) != 1 || history[0].ID != adjacent {
		t.Fatalf("history for the model lost the adjacent message or retained the deleted one: %+v", history)
	}
	var preserved string
	sqltest.Require(t, store.Pool.QueryRowContext(ctx, `SELECT body FROM messages WHERE message_id=?1`, source).Scan(&preserved))
	if preserved != removed {
		t.Fatal("the soft deletion rewrote the stored transcript")
	}
	t.Logf("rollback fixture session=%s message=%s", session.ID, source)
}

func TestMessageSnippetCentersTheMatch(t *testing.T) {
	body := "第一段很长的开场白，用来测试摘要会不会把命中的词放在中间。\n然后才提到 Kindle Paperwhite 的价格。"
	got := chatdata.MessageSnippet(body, "kindle", 6)
	if got != "…然后才提到 Kindle Paper…" {
		t.Fatalf("snippet = %q", got)
	}
	for _, tc := range []struct {
		body, query, want string
	}{
		{"很长很长很长的开场白；甲  乙；后面的说明", "甲  乙", "…；甲 乙；…"},
		{"很长很长很长的开场白；甲\n\t乙；后面的说明", "甲\n\t乙", "…；甲 乙；…"},
		{"很长很长很长的开场白；İSTANBUL；后面的说明", "istanbul", "…；İSTANBUL；…"},
	} {
		if got := chatdata.MessageSnippet(tc.body, tc.query, 1); got != tc.want {
			t.Errorf("query %q: snippet = %q, want %q", tc.query, got, tc.want)
		}
	}
}
