package widgets_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	inference "github.com/dearsprout/sprout/internal/adapters/model"
	"github.com/dearsprout/sprout/internal/adapters/sqlite"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	"github.com/dearsprout/sprout/internal/features/widgets"
	data "github.com/dearsprout/sprout/internal/features/widgets/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/shared/record"
	server "github.com/dearsprout/sprout/internal/transport/http"
)

const treeHTML = "<p>雪花</p>\n<script>let spin=2</script>"

func widgetSource(t *testing.T, ctx context.Context, s *sqlite.Store, sid string) chatdata.Message {
	t.Helper()
	_, err := s.Submit(ctx, workdata.Submission{SessionID: sid, Text: "做两张卡片"})
	sqltest.Require(t, err)
	w, err := s.Claim(ctx, "cards", time.Minute)
	sqltest.Require(t, err)
	service := widgets.Service{Store: s}
	first, second := record.NewID(), record.NewID()
	sqltest.Require(t, service.Create(ctx, w, first, "<p>钟</p>", "时钟", "会走的时钟", false))
	sqltest.Require(t, service.Create(ctx, w, second, treeHTML, "3D 圣诞树", "飘雪和旋转的树", false))
	sqltest.Require(t, s.Finish(ctx, w, "看这里"+data.Token(first)+data.Token(second), ""))
	m, err := s.Messages(ctx, sid, 1)
	sqltest.Require(t, err)
	if len(m) != 1 || len(m[0].Cards) != 2 {
		t.Fatal(m)
	}
	return m[0]
}

func TestWidgetReplyAdmissionReplayAndContinuation(t *testing.T) {
	s, ctx := sqltest.Database(t)
	sid := sqltest.TaskMovePrimary(t, s).ID
	source := widgetSource(t, ctx, s, sid)
	card := source.Cards[1]
	api := server.New(s, server.Config{Models: []string{"fixture"}})
	path := "/api/v1/sessions/" + sid + "/messages"
	post := func(route, body string, status int) []byte {
		t.Helper()
		raw := sqltest.PCRequest(t, api, "POST", route, body, status)
		if status == 404 && !strings.Contains(string(raw), "reply_source_not_found") {
			t.Fatalf("missing source: %s", raw)
		}
		return raw
	}
	body := func(id, msg, widget string) string {
		return fmt.Sprintf(`{"id":%q,"text":"慢一点","replyTo":{"messageId":%q,"widgetId":%q}}`, id, msg, widget)
	}
	bad := body("bad", source.ID, card.ID)
	for _, raw := range []string{`null`, `false`, `1`, `""`, `"abc"`, `"AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"`, `"0000000000000000000000000000000g"`} {
		post(path, strings.Replace(bad, fmt.Sprintf("%q", card.ID), raw, 1), 400)
	}
	post(path, body("bad", "", card.ID), 400)
	post(path, strings.Replace(bad, `"text":`, `"targetWorkId":"active","text":`, 1), 400)
	post(path, strings.Replace(bad, `"messageId":`, `"artifactId":"picture","messageId":`, 1), 400)
	for _, kind := range []chatdata.SessionKind{chatdata.SessionApp, chatdata.SessionSideChat} {
		other, err := s.CreateSession(ctx, chatdata.SessionInput{Kind: kind})
		sqltest.Require(t, err)
		post("/api/v1/sessions/"+other.ID+"/messages", bad, 400)
	}
	for _, input := range []workdata.Submission{
		{ReplyTo: &chatdata.ReplyInput{WidgetID: card.ID}},
		{ReplyTo: &chatdata.ReplyInput{MessageID: source.ID, WidgetID: "bad"}},
		{ReplyTo: &chatdata.ReplyInput{MessageID: source.ID, WidgetID: card.ID}, Scheduled: true},
		{ReplyTo: &chatdata.ReplyInput{MessageID: source.ID, WidgetID: card.ID, ReplyImage: &chatdata.ReplyImage{ArtifactID: "picture"}}},
	} {
		input.SessionID, input.Text = sid, "不接受"
		if _, err := s.Submit(ctx, input); !errors.Is(err, record.ErrInvalid) {
			t.Fatalf("invalid submission: %v", err)
		}
	}
	post(path, body("bad", "missing", card.ID), 404)
	post(path, body("bad", source.ID, record.NewID()), 404)
	// A real card in this session is insufficient without that exact placement.
	other := widgetSource(t, ctx, s, sid)
	post(path, body("bad", other.ID, card.ID), 404)
	_, err := s.Pool.ExecContext(ctx, `UPDATE message_parts
		SET cards_json=json_set(cards_json,'$[0].sessionId','other','$[1].kind','task') WHERE event_seq=?`, other.Seq)
	sqltest.Require(t, err)
	for _, ref := range other.Cards {
		post(path, body("bad", other.ID, ref.ID), 404)
	}
	var count int
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, "SELECT count(*) FROM work_items WHERE work_id='bad'").Scan(&count))
	if count != 0 {
		t.Fatal("invalid reply survived rollback")
	}

	valid := body("selected", source.ID, card.ID)
	var accepted workdata.Work
	sqltest.Require(t, json.Unmarshal(post(path, valid, 202), &accepted))
	if accepted.ReplyTo.WidgetID != card.ID || accepted.ReplyTo.MessageID != source.ID {
		t.Fatal(accepted.Submission)
	}
	post(path, valid, 202)
	post(path, body("selected", source.ID, source.Cards[0].ID), 409)
	post(path, fmt.Sprintf(`{"id":"selected","text":"慢一点","replyTo":{"messageId":%q}}`, source.ID), 409)
	msgs, err := s.Messages(ctx, sid, 20)
	sqltest.Require(t, err)
	if len(msgs) != 5 {
		t.Fatal(msgs)
	}
	reply := msgs[4]
	want := &chatdata.ReplyTo{ReplyInput: chatdata.ReplyInput{MessageID: source.ID, WidgetID: card.ID}, Title: "助理的消息", Summary: card.Title}
	check := func(m chatdata.Message) {
		t.Helper()
		if m.Text != "慢一点" || !reflect.DeepEqual(m.ReplyTo, want) {
			t.Fatalf("reply snapshot: %+v", m)
		}
	}
	check(reply)
	for _, query := range []string{"", "?around=" + reply.ID + "&limit=1"} {
		var got []chatdata.Message
		raw := sqltest.PCRequest(t, api, "GET", path+query, "", 200)
		sqltest.Require(t, json.Unmarshal(raw, &got))
		if !strings.Contains(string(raw), `"widgetId":"`+card.ID+`"`) {
			t.Fatalf("wire: %s", raw)
		}
		check(got[len(got)-1])
	}
	sqltest.ReadMessageReplySSE(t, ctx, api, sid, reply)
	post(path, body("bad", reply.ID, card.ID), 404)

	w, err := s.Claim(ctx, "connect", time.Minute)
	sqltest.Require(t, err)
	sqltest.Require(t, s.WaitForConnector(ctx, w, "apple_calendar", "日历"))
	sqltest.Require(t, s.Finish(ctx, w, "连接日历", ""))
	sqltest.Require(t, s.ResumeConnectorChats(ctx, "apple_calendar"))
	next, err := s.Claim(ctx, "resume", time.Minute)
	sqltest.Require(t, err)
	ref, _, err := s.MessageReplyContext(ctx, next)
	sqltest.Require(t, err)
	if next.ParentID != w.ID || next.ReplyTo.WidgetID != card.ID || len(ref.Widgets) != 1 || ref.Widgets[0].ID != card.ID {
		t.Fatal("lost selected widget on resume", next.Submission, ref)
	}
	_, err = s.Pool.ExecContext(ctx, "UPDATE chat_events SET visibility='hidden' WHERE event_seq=?", source.Seq)
	sqltest.Require(t, err)
	post(path, bad, 404)
	_, err = s.Pool.ExecContext(ctx, "UPDATE chat_events SET visibility='visible' WHERE event_seq=?", source.Seq)
	sqltest.Require(t, err)
	// Assistant deletions cannot be requested via the user-facing endpoint.
	_, err = s.Pool.ExecContext(ctx, "UPDATE messages SET deleted_at=utc_now() WHERE event_seq=?", source.Seq)
	sqltest.Require(t, err)
	post(path, bad, 404)
	post(path, valid, 202)
	ref, text, err := s.MessageReplyContext(ctx, accepted)
	sqltest.Require(t, err)
	if len(ref.Widgets) != 0 || text != "" || ref.Summary != "" {
		t.Fatal("deleted source reached the model", ref, text)
	}

}

func TestWidgetReplyModelCanReadAndRevise(t *testing.T) {
	s, ctx := sqltest.Database(t)
	sid := sqltest.TaskMovePrimary(t, s).ID
	source := widgetSource(t, ctx, s, sid)
	first, card := source.Cards[0], source.Cards[1]
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []struct{ Role, Content string }
			Tools    []struct{ Function struct{ Name string } }
		}
		if err := sqltest.DecodeModelFixture(r.Body, &req); err != nil || len(req.Messages) == 0 {
			t.Error("model request", err)
			w.WriteHeader(400)
			return
		}
		last := req.Messages[len(req.Messages)-1]
		finish := func(text string) {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":%q}}]}`, text)
		}
		if last.Role == "user" {
			names := map[string]bool{}
			for _, spec := range req.Tools {
				names[spec.Function.Name] = true
			}
			for _, need := range []string{data.ReadHTML, data.ReviseHTML} {
				if !names[need] || !strings.Contains(last.Content, need) {
					t.Errorf("missing tool or guidance: %s", need)
				}
			}
			for _, need := range []string{card.Title, card.Summary, `"widget_id":"` + card.ID + `"`} {
				if !strings.Contains(last.Content, need) {
					t.Errorf("missing quoted card %q: %s", need, last.Content)
				}
			}
			if strings.Contains(last.Content, "列出卡片") {
				if !strings.Contains(last.Content, first.ID) || !strings.Contains(last.Content, first.Title) || strings.Contains(last.Content, `"selected_widget"`) {
					t.Errorf("whole message quote: %s", last.Content)
				}
				finish("时钟和圣诞树")
				return
			}
			if !strings.Contains(last.Content, `"selected_widget"`) || strings.Contains(last.Content, first.ID) || strings.Contains(last.Content, "spin=2") {
				t.Errorf("selected card quote: %s", last.Content)
			}
			sqltest.WriteToolCall(w, "inspect", data.ReadHTML, fmt.Sprintf(`{"widget_id":%q}`, card.ID))
			return
		}
		var result struct {
			HTML  string `json:"html"`
			Token string `json:"embed_token"`
		}
		if last.Role != "tool" || json.Unmarshal([]byte(last.Content), &result) != nil {
			t.Errorf("invalid result %.240s", last.Content)
		}
		if result.HTML == treeHTML {
			sqltest.WriteToolCall(w, "slow", data.ReviseHTML, fmt.Sprintf(`{"widget_id":%q,"edits":[{"old_text":"spin=2","new_text":"spin=1"}]}`, card.ID))
			return
		}
		if len(data.IDs(result.Token)) != 1 {
			t.Errorf("missing revision receipt: %.240s", last.Content)
		}
		finish("已减速" + result.Token)
	}))
	defer model.Close()
	run := sqltest.NewRuntime(s, inference.Config{Endpoint: model.URL, Model: "fixture"}, nil, nil, nil, nil)
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	done := make(chan struct{})
	go func() { defer close(done); _ = run.Run(ctx) }()
	defer func() { cancel(); <-done }()
	turn := func(text, id string) {
		t.Helper()
		w, err := s.Submit(ctx, workdata.Submission{SessionID: sid, Kind: "chat", Text: text, Model: "fixture", ReplyTo: &chatdata.ReplyInput{MessageID: source.ID, WidgetID: id}})
		sqltest.Require(t, err)
		for {
			saved, err := s.WorkByID(ctx, sid, w.ID)
			sqltest.Require(t, err)
			if saved.State == "completed" {
				return
			}
			if saved.State == "failed" || saved.State == "cancelled" {
				t.Fatalf("work ended %s: %.150s", saved.State, saved.Error)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	turn("列出卡片", "")
	turn("只改转速", card.ID)
	history, err := s.Messages(ctx, sid, 20)
	sqltest.Require(t, err)
	if len(history) != 6 || !reflect.DeepEqual(history[1], source) || len(history[5].Cards) != 1 {
		t.Fatal("changed source or missing revision", history)
	}
	newID := history[5].Cards[0].ID
	got, err := s.Widget(ctx, sid, newID)
	sqltest.Require(t, err)
	if newID == card.ID || got.HTML != strings.Replace(treeHTML, "spin=2", "spin=1", 1) || got.DisplayText != card.Title || got.FallbackText != card.Summary {
		t.Fatal(got)
	}
}
