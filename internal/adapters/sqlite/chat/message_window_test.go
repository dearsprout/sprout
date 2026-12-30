package chat_test

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	notificationsdata "github.com/dearsprout/sprout/internal/features/notifications/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	server "github.com/dearsprout/sprout/internal/transport/http"
)

func TestMessageWindowAroundNotification(t *testing.T) {
	s, ctx := sqltest.Database(t)
	app := httptest.NewServer(server.New(s, server.Config{}))
	defer app.Close()
	const installation = "ea2f05e2-051b-4579-9a01-9cc4b91e7a46"
	token := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{229}, 32))
	request := func(method, path, body string, want int) []byte {
		t.Helper()
		r, err := http.NewRequestWithContext(ctx, method, app.URL+path, strings.NewReader(body))
		sqltest.Require(t, err)
		if strings.HasPrefix(path, "/api/v1/ios/") {
			r.Header.Set("X-Sprout-Installation-Token", token)
		}
		if body != "" {
			r.Header.Set("Content-Type", "application/json")
		}
		response, err := app.Client().Do(r)
		sqltest.Require(t, err)
		defer response.Body.Close()
		data, err := io.ReadAll(response.Body)
		sqltest.Require(t, err)
		if response.StatusCode != want {
			t.Fatalf("%s %s status=%d, want %d: %.350s", method, path, response.StatusCode, want, data)
		}
		return data
	}
	installPath := "/api/v1/ios/installations/" + installation
	request("PUT", installPath, `{"alarmKitAuthorization":"unknown"}`, 200)
	request("PATCH", installPath+"/notifications", `{"enabled":true,"authorization":"authorized","deviceToken":"686973746f72792d77696e646f772d70726f6265"}`, 200)
	chat, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "Notification history"})
	sqltest.Require(t, err)
	other, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "Other chat"})
	sqltest.Require(t, err)
	anchor := "notification:" + strings.Repeat("界", 128) + ":42"
	first, before, hidden, foreign := recorderr.NewID(), recorderr.NewID(), recorderr.NewID(), recorderr.NewID()
	later := make([]string, 1002)
	for i := range later {
		later[i] = recorderr.NewID()
	}
	appendMessage := func(tx *common.Tx, sid, id string) {
		t.Helper()
		sqltest.Require(t, transaction.AppendEventAt(ctx, tx, sid, "", "message.created", "history fixture", "assistant", nil, id, time.Now()))
	}
	sqltest.Require(t, s.Write(ctx, func(tx *common.Tx) error {
		appendMessage(tx, chat.ID, first)
		appendMessage(tx, other.ID, foreign)
		appendMessage(tx, chat.ID, before)
		if err := transaction.AppendNotifiableAssistantMessage(ctx, tx, chat.ID, "", "original notification", nil, anchor, time.Now()); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO quick_replies(session_id,event_seq,options_json)
			SELECT ?1,event_seq,'[{"id":"one","text":"One"},{"id":"two","text":"Two"}]'
			FROM messages WHERE message_id=?2`, chat.ID, anchor)
		return err
	}))
	fork, err := s.CreateSession(ctx, chatdata.SessionInput{
		Kind: chatdata.SessionSideChat, Mode: chatdata.SessionFork, SourceSessionID: chat.ID, SourceMessageID: anchor,
	})
	sqltest.Require(t, err)
	forkMessage := recorderr.NewID()
	sqltest.Require(t, s.Write(ctx, func(tx *common.Tx) error {
		appendMessage(tx, fork.ID, forkMessage)
		appendMessage(tx, chat.ID, hidden)
		if _, err := tx.ExecContext(ctx, "UPDATE chat_events SET visibility='hidden' WHERE message_id=?1", hidden); err != nil {
			return err
		}
		for _, id := range later {
			appendMessage(tx, chat.ID, id)
		}
		return nil
	}))
	var notificationID string
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT notification_id FROM ios_notifications
		WHERE session_id=?1 AND installation_id=?2`, chat.ID, installation).Scan(&notificationID))
	var target notificationsdata.Target
	sqltest.Require(t, json.Unmarshal(request("GET", installPath+"/notifications/"+notificationID, "", 200), &target))
	if target.SessionID != chat.ID || target.MessageID != anchor {
		t.Fatalf("unexpected notification target: %+v", target)
	}
	historyPath := func(sessionID string) string { return "/api/v1/sessions/" + sessionID + "/messages" }
	windowPath := func(sessionID, messageID string, limit int) string {
		return historyPath(sessionID) + "?around=" + url.QueryEscape(messageID) + fmt.Sprintf("&limit=%d", limit)
	}
	checkWindow := func(path string, want []string) []byte {
		t.Helper()
		body := request("GET", path, "", 200)
		var messages []chatdata.Message
		sqltest.Require(t, json.Unmarshal(body, &messages))
		requireMessageIDs(t, messages, want)
		for i := 1; i < len(messages); i++ {
			if messages[i-1].Seq >= messages[i].Seq {
				t.Fatal("history window is not strictly ascending")
			}
		}
		return body
	}
	checkWindow(historyPath(chat.ID)+"?limit=1000", later[2:])
	path := windowPath(target.SessionID, target.MessageID, 4)
	want := []string{first, before, anchor, later[0]}
	if !bytes.Equal(checkWindow(path, want), checkWindow(path, want)) {
		t.Fatal("repeated reads changed the history window")
	}
	checkWindow(windowPath(chat.ID, anchor, 1), []string{anchor})
	checkWindow(historyPath(chat.ID)+"?around="+url.QueryEscape(anchor), append([]string{first, before, anchor}, later[:197]...))
	checkWindow(windowPath(chat.ID, first, 4), []string{first, before, anchor, later[0]})
	checkWindow(windowPath(chat.ID, later[len(later)-1], 4), later[len(later)-4:])
	checkWindow(windowPath(fork.ID, anchor, 10), []string{first, before, anchor, forkMessage})
	checkWindow(windowPath(fork.ID, forkMessage, 3), []string{before, anchor, forkMessage})
	var original, inherited []chatdata.Message
	sqltest.Require(t, json.Unmarshal(checkWindow(windowPath(chat.ID, anchor, 1), []string{anchor}), &original))
	sqltest.Require(t, json.Unmarshal(checkWindow(windowPath(fork.ID, anchor, 1), []string{anchor}), &inherited))
	if original[0].QuickReplies == nil || inherited[0].QuickReplies != nil {
		t.Fatal("window did not preserve quick replies' conversation scope")
	}
	for _, path := range []string{
		windowPath(other.ID, anchor, 4), windowPath(chat.ID, foreign, 4), windowPath(fork.ID, later[0], 4),
		windowPath(chat.ID, hidden, 4), windowPath(chat.ID, recorderr.NewID(), 4), windowPath(chat.ID, "", 4),
		windowPath(chat.ID, "invalid\nanchor", 4), windowPath(recorderr.NewID(), anchor, 4),
	} {
		request("GET", path, "", 404)
	}
	request("GET", path+"&around=duplicate", "", 400)
	request("GET", historyPath(chat.ID)+"?around=%ZZ", "", 400)
	request("GET", windowPath(chat.ID, anchor, 1001), "", 400)
	forkPath := "/api/v1/sessions/" + fork.ID
	request("PATCH", forkPath, `{"archived":true}`, 200)
	request("GET", windowPath(fork.ID, anchor, 4), "", 404)
	checkWindow(historyPath(fork.ID), []string{first, before, anchor, forkMessage})
	request("PATCH", forkPath, `{"archived":false}`, 200)
	checkWindow(windowPath(fork.ID, anchor, 4), []string{first, before, anchor, forkMessage})
	request("DELETE", forkPath, "", 204)
	request("GET", windowPath(fork.ID, forkMessage, 4), "", 404)
	checkWindow(historyPath(fork.ID), nil)
}

func TestMessageWindowsExcludeHiddenEventsBeforeLimit(t *testing.T) {
	s, ctx := sqltest.Database(t)
	chat, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "Visible history"})
	sqltest.Require(t, err)
	first, anchor, hidden := recorderr.NewID(), recorderr.NewID(), recorderr.NewID()
	sqltest.Require(t, s.Write(ctx, func(tx *common.Tx) error {
		for _, id := range []string{first, hidden, anchor} {
			if err := transaction.AppendEventAt(ctx, tx, chat.ID, "", "message.created", "searchable history", "assistant", nil, id, time.Now()); err != nil {
				return err
			}
		}
		_, err := tx.ExecContext(ctx, "UPDATE chat_events SET visibility='hidden' WHERE message_id=?1", hidden)
		return err
	}))
	fork, err := s.CreateSession(ctx, chatdata.SessionInput{
		Kind: chatdata.SessionSideChat, Mode: chatdata.SessionFork, SourceSessionID: chat.ID, SourceMessageID: anchor,
	})
	sqltest.Require(t, err)
	for _, sid := range []string{chat.ID, fork.ID} {
		sqltest.Require(t, s.Write(ctx, func(tx *common.Tx) error {
			id := recorderr.NewID()
			if err := transaction.AppendEventAt(ctx, tx, sid, "", "message.created", "hidden recent history", "assistant", nil, id, time.Now()); err != nil {
				return err
			}
			_, err := tx.ExecContext(ctx, "UPDATE chat_events SET visibility='hidden' WHERE message_id=?1", id)
			return err
		}))
		latest, err := s.Messages(ctx, sid, 2)
		sqltest.Require(t, err)
		requireMessageIDs(t, latest, []string{first, anchor})
		around, err := s.MessagesAround(ctx, sid, anchor, 2)
		sqltest.Require(t, err)
		requireMessageIDs(t, around, []string{first, anchor})
	}
}
