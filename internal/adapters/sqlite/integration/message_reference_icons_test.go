package integration_test

import (
	"bytes"
	"encoding/json"
	"slices"
	"testing"

	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	feeddata "github.com/dearsprout/sprout/internal/features/feed/contract"
	ideasdata "github.com/dearsprout/sprout/internal/features/ideas/contract"
	server "github.com/dearsprout/sprout/internal/transport/http"
)

func TestCardIconsFollowCurrentTargets(t *testing.T) {
	s, session, id, input := sqltest.CompletionIdeaFixture(t, "markdown")
	ctx := t.Context()
	app := server.New(s, server.Config{Models: []string{"fixture"}})
	path := "/api/v1/sessions/" + session + "/messages"
	detail, err := s.IdeaDetail(ctx, id)
	sqltest.Require(t, err)
	activation, err := s.ExecuteIdea(ctx, id, input)
	sqltest.Require(t, err)
	var builtin ideasdata.Execution
	sqltest.Require(t, json.Unmarshal(sqltest.PCRequest(t, app, "POST", "/api/v1/ideas/short-story-practice/execute",
		`{"sessionId":"`+session+`","requestId":"reading","mode":"selectedItems","itemIds":["weekly-plan","reading-log"]}`, 201), &builtin))
	_, err = s.Pool.ExecContext(ctx, `INSERT INTO feed_posts(post_id,origin,title,body,icon)
		VALUES('post','generated','标题','正文','rocket')`)
	sqltest.Require(t, err)
	for range 2 {
		sqltest.PCRequest(t, app, "POST", path, `{"text":"再说说","feedPostId":"post","replyTo":{"messageId":"`+activation.UserMessageID+`"}}`, 202)
	}
	_, err = s.Pool.ExecContext(ctx, `UPDATE feed_posts SET icon='microscope' WHERE post_id='post'`)
	sqltest.Require(t, err)

	read := func(query string) []chatdata.Message {
		t.Helper()
		var messages []chatdata.Message
		sqltest.Require(t, json.Unmarshal(sqltest.PCRequest(t, app, "GET", path+query, "", 200), &messages))
		return messages
	}
	check := func(messages []chatdata.Message) {
		t.Helper()
		if len(messages) != 7 || messages[0].ID != activation.UserMessageID || detail.Icon == "" ||
			messages[0].Cards[0].IconName != detail.Icon || messages[1].Cards[0].Icon == nil ||
			messages[3].ID != builtin.UserMessageID || messages[3].Cards[0].IconName != "open_book" ||
			!slices.Equal(messages[3].Cards[0].SelectedItemIDs, []string{"weekly-plan", "reading-log"}) || len(messages[0].Cards[0].SelectedItemIDs) == 0 {
			t.Fatalf("idea and app references: %+v", messages)
		}
		for _, msg := range messages[5:] {
			if len(msg.Cards) != 1 || msg.Cards[0].IconName != "microscope" ||
				msg.ReplyTo == nil || msg.ReplyTo.MessageID != activation.UserMessageID {
				t.Fatalf("mixed references: %+v", msg.Cards)
			}
		}
	}
	history := read("")
	check(history)
	check(read("?around=" + builtin.UserMessageID + "&limit=7"))
	for _, index := range []int{0, 3, 5} {
		sqltest.ReadMessageReplySSE(t, ctx, app, session, history[index])
	}

	sqltest.Require(t, s.DeleteFeedPost(ctx, "post", feeddata.Mutation{}))
	_, err = s.Pool.ExecContext(ctx, `UPDATE ideas SET is_active=false, retired_at=utc_now() WHERE idea_id=?1`, id)
	sqltest.Require(t, err)
	for _, index := range []int{0, 5} {
		raw := sqltest.PCRequest(t, app, "GET", path+"?limit=1&around="+history[index].ID, "", 200)
		if bytes.Contains(raw, []byte(`"iconName"`)) || !bytes.Contains(raw, []byte(history[index].Cards[0].Title)) {
			t.Fatalf("missing target should keep the snapshot without iconName: %s", raw)
		}
		history[index].Cards[0].IconName = ""
		sqltest.ReadMessageReplySSE(t, ctx, app, session, history[index])
	}
	var persisted int
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT
		(SELECT count(*) FROM message_parts WHERE instr(cards_json,'"iconName"')) +
		(SELECT count(*) FROM chat_events WHERE event_name='message.created' AND instr(payload_json,'"iconName"'))`).Scan(&persisted))
	if persisted != 0 {
		t.Fatal("iconName was written to a message or event")
	}
}
