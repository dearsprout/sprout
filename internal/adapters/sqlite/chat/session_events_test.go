package chat_test

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	chat "github.com/dearsprout/sprout/internal/features/chat/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/shared/record"
	server "github.com/dearsprout/sprout/internal/transport/http"
)

func TestConversationStreamLiveAndReplay(t *testing.T) {
	s, ctx := sqltest.Database(t)
	room, err := s.CreateSession(ctx, chat.SessionInput{Title: "stream"})
	sqltest.Require(t, err)
	handler := server.New(s, server.Config{Models: []string{"fixture"}})
	instance := httptest.NewServer(handler)
	t.Cleanup(instance.Close)
	client := instance.Client()
	client.Timeout = 8 * time.Second
	path := "/api/v1/sessions/" + room.ID
	connect := func(last, after int64) func(string) chat.Event {
		url := fmt.Sprintf("%s%s/events?afterSeq=%d", instance.URL, path, after)
		req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
		sqltest.Require(t, err)
		if last > 0 {
			req.Header.Set("Last-Event-ID", strconv.FormatInt(last, 10))
		}
		res, err := client.Do(req)
		sqltest.Require(t, err)
		t.Cleanup(func() { res.Body.Close() })
		if res.StatusCode != 200 {
			t.Fatal(res.Status)
		}
		scan := bufio.NewScanner(res.Body)
		return func(kind string) chat.Event {
			t.Helper()
			var id string
			for scan.Scan() {
				line := scan.Text()
				switch {
				case strings.HasPrefix(line, "event:"):
					t.Fatal("unexpected named event", line)
				case strings.HasPrefix(line, "id: "):
					id = line[4:]
				case strings.HasPrefix(line, "data: "):
					var event chat.Event
					d := json.NewDecoder(strings.NewReader(line[6:]))
					d.DisallowUnknownFields()
					sqltest.Require(t, d.Decode(&event))
					if event.Type != kind || strconv.FormatInt(event.Seq, 10) != id || event.CreatedAt.IsZero() {
						t.Fatalf("want %s, got %s", kind, line)
					}
					return event
				}
			}
			t.Fatalf("waiting for %s: %v", kind, scan.Err())
			return chat.Event{}
		}
	}
	live := connect(0, 0)
	id := record.NewID()
	sqltest.Require(t, s.Write(ctx, func(tx *common.Tx) error {
		_, err := transaction.AppendCardMessage(ctx, tx, room.ID, "", chat.Message{ID: id, Role: "user", Text: "private content", Cards: []chat.Card{{Kind: "link", Title: "link", ID: "resource", URL: "https://example.org"}}})
		return err
	}))
	checkHistory := func(e chat.Event) {
		t.Helper()
		for _, suffix := range []string{"/messages", "/messages?around=" + id} {
			var msgs []json.RawMessage
			sqltest.Require(t, json.Unmarshal(sqltest.PCRequest(t, handler, "GET", path+suffix, "", 200), &msgs))
			if len(msgs) != 1 || !bytes.Equal(msgs[0], e.Data) {
				t.Fatalf("history %s, event %s", msgs, e.Data)
			}
		}
	}
	first := live("message.created")
	checkHistory(first)
	_, err = s.SetMessageReaction(ctx, room.ID, id, "👍")
	sqltest.Require(t, err)
	changed := live("message.updated")
	checkHistory(changed)
	if len(sqltest.EventMessage(t, changed).Reactions) != 1 {
		t.Fatal(string(changed.Data))
	}
	replay := connect(0, 0)
	for _, kind := range []string{"message.created", "message.updated"} {
		checkHistory(replay(kind))
	}
	sqltest.Require(t, s.DeleteMessage(ctx, room.ID, id))
	deleted := live("message.deleted")
	if string(deleted.Data) != fmt.Sprintf(`{"messageId":%q}`, id) {
		t.Fatal(string(deleted.Data))
	}
	tombstones := connect(0, 0)
	for _, kind := range []string{"message.created", "message.updated"} {
		e := tombstones(kind)
		checkHistory(e)
		if !sqltest.EventMessage(t, e).Deleted || bytes.Contains(e.Data, []byte("private content")) {
			t.Fatal(string(e.Data))
		}
	}
	tombstones("message.deleted")
	type item struct{ kind, body string }
	list := []item{{"work.queued", ""}, {"work.running", ""}, {"work.completed", ""}, {"work.cancelled", ""}, {"work.failed", `{"error":"failed safely"}`}}
	for _, kind := range []string{"approval.updated", "browser.updated", "app.updated", "goal.updated", "task.updated", "artifact.updated"} {
		list = append(list, item{kind, `{"id":"item"}`})
	}
	for _, state := range []string{"building", "needs_user_input", "failed", "completed"} {
		list = append(list, item{"idea.updated", fmt.Sprintf(`{"id":"idea","state":%q}`, state)})
	}
	sqltest.Require(t, s.Write(ctx, func(tx *common.Tx) error {
		for _, v := range list {
			var data json.RawMessage
			var text string
			if v.kind == "work.failed" {
				text = "failed safely"
			} else if v.body != "" {
				data = json.RawMessage(v.body)
			}
			if err := transaction.AppendEvent(ctx, tx, room.ID, "request", v.kind, text, "", data); err != nil {
				return err
			}
		}
		return nil
	}))
	header := connect(deleted.Seq, first.Seq)
	query := connect(0, deleted.Seq)
	prev := deleted.Seq
	for _, v := range list {
		e := live(v.kind)
		if e.Seq <= prev || e.WorkID != "request" || string(e.Data) != v.body {
			t.Fatalf("envelope: %+v", e)
		}
		prev = e.Seq
		for _, other := range []chat.Event{header(v.kind), query(v.kind)} {
			if e.Seq != other.Seq || e.WorkID != other.WorkID || !e.CreatedAt.Equal(other.CreatedAt) || !bytes.Equal(e.Data, other.Data) {
				t.Fatalf("live %+v, replay %+v", e, other)
			}
		}
	}
}

func TestFirstMessageReplyAndInFlightRestrictions(t *testing.T) {
	s, ctx := sqltest.Database(t)
	main, err := s.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	id := record.NewID()
	sqltest.Require(t, s.Write(ctx, func(tx *common.Tx) error {
		return transaction.AppendEventAt(ctx, tx, main.ID, "", "message.created", "source", "assistant", nil, id, time.Now())
	}))
	handler := server.New(s, server.Config{Models: []string{"fixture"}})
	path := "/api/v1/sessions/" + record.NewID()
	work := record.NewID()
	base := fmt.Sprintf(`{"requestId":%q,"mode":"fork","sourceSessionId":%q,"sourceMessageId":%q,"text":"reply"`, work, main.ID, id)
	for _, invalid := range []string{`null`, `{}`, `{"points":[]}`, `{"messageId":"a","artifactId":"file","times":[],"points":[]}`, `{"messageId":"a","widgetId":"widget","stickerId":"sticker"}`} {
		sqltest.PCRequest(t, handler, "POST", path+"/first-message", base+`,"replyTo":`+invalid+"}", 400)
	}
	body := base + fmt.Sprintf(`,"replyTo":{"messageId":%q}}`, id)
	for range 2 {
		sqltest.PCRequest(t, handler, "POST", path+"/first-message", body, 202)
	}
	sqltest.PCRequest(t, handler, "POST", path+"/first-message", base+"}", 409)
	sqltest.PCRequest(t, handler, "POST", path+"/messages", fmt.Sprintf(`{"targetWorkId":%q,"text":"extra","replyTo":{"messageId":%q}}`, work, id), 400)
	var msgs []chat.Message
	sqltest.Require(t, json.Unmarshal(sqltest.PCRequest(t, handler, "GET", path+"/messages", "", 200), &msgs))
	if len(msgs) != 2 || msgs[1].ReplyTo == nil || msgs[1].ReplyTo.MessageID != id {
		t.Fatalf("fork history %+v", msgs)
	}
}

func TestSessionEventCursorHeader(t *testing.T) {
	s, ctx := sqltest.Database(t)
	room, err := s.CreateSession(ctx, chat.SessionInput{Title: "cursor"})
	sqltest.Require(t, err)
	handler := server.New(s, server.Config{Models: []string{"fixture"}})
	path := "/api/v1/sessions/" + room.ID

	readCursor := func(suffix string) (string, []chat.Message) {
		t.Helper()
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1"+path+suffix, nil)
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s = %d: %s", suffix, rec.Code, rec.Body.String())
		}
		var msgs []chat.Message
		sqltest.Require(t, json.Unmarshal(rec.Body.Bytes(), &msgs))
		return rec.Header().Get("X-Sprout-Event-Cursor"), msgs
	}

	// Empty session starts at 0.
	if got, _ := readCursor("/messages"); got != "0" {
		t.Fatalf("empty session cursor = %q, want 0", got)
	}

	// Active queued chat turn rewinds before its first visible event (the user message).
	turn1, err := s.Submit(ctx, workdata.Submission{SessionID: room.ID, Kind: workdata.KindChat, Text: "first"})
	sqltest.Require(t, err)
	got, msgs := readCursor("/messages")
	if len(msgs) != 1 {
		t.Fatalf("messages = %+v", msgs)
	}
	if want := strconv.FormatInt(msgs[0].Seq-1, 10); got != want {
		t.Fatalf("active turn cursor = %q, want %q", got, want)
	}

	// Anchored around reads omit the live cursor header.
	if got, _ := readCursor("/messages?around=" + msgs[0].ID); got != "" {
		t.Fatalf("around cursor = %q, want empty", got)
	}

	// Complete turn1 and add trailing non-message events plus an active background feed work.
	sqltest.Require(t, s.Write(ctx, func(tx *common.Tx) error {
		if err := transaction.AppendEvent(ctx, tx, room.ID, turn1.ID, "message.created", "reply", "assistant", nil); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE work_items SET status='completed',terminalized_at=utc_now(),updated_at=utc_now() WHERE work_id=?1`, turn1.ID); err != nil {
			return err
		}
		if err := transaction.AppendEvent(ctx, tx, room.ID, turn1.ID, "work.completed", "", "", nil); err != nil {
			return err
		}
		return transaction.AppendEvent(ctx, tx, room.ID, "", "app.updated", "", "", json.RawMessage(`{"appId":"app-1"}`))
	}))
	_, err = s.Submit(ctx, workdata.Submission{SessionID: room.ID, Kind: workdata.KindFeed, Text: "bg"})
	sqltest.Require(t, err)

	events, err := s.Events(ctx, room.ID, 0, 100)
	sqltest.Require(t, err)
	head := events[len(events)-1].Seq
	if got, _ := readCursor("/messages"); got != strconv.FormatInt(head, 10) {
		t.Fatalf("idle chat with active background cursor = %q, want head %d", got, head)
	}

	// Latest chat turn failed: rewind to just before its user message so clients show the failure notice.
	turn2, err := s.Submit(ctx, workdata.Submission{SessionID: room.ID, Kind: workdata.KindChat, Text: "will fail"})
	sqltest.Require(t, err)
	sqltest.Require(t, s.Write(ctx, func(tx *common.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE work_items SET status='failed',terminalized_at=utc_now(),updated_at=utc_now() WHERE work_id=?1`, turn2.ID); err != nil {
			return err
		}
		return transaction.AppendEvent(ctx, tx, room.ID, turn2.ID, "work.failed", "boom", "", nil)
	}))
	got, msgs = readCursor("/messages")
	failedUserSeq := msgs[len(msgs)-1].Seq
	if want := strconv.FormatInt(failedUserSeq-1, 10); got != want {
		t.Fatalf("failed turn cursor = %q, want %q", got, want)
	}
}
