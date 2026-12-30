package chat_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	inference "github.com/dearsprout/sprout/internal/adapters/model"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	chat "github.com/dearsprout/sprout/internal/features/chat/contract"
	w "github.com/dearsprout/sprout/internal/features/work/contract"
)

func TestReactionOnlyAndNextTurn(t *testing.T) {
	s, ctx := sqltest.Database(t)
	session, err := s.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	work, err := s.Submit(ctx, w.Submission{SessionID: session.ID, Text: "请帮我看一下"})
	sqltest.Require(t, err)
	sqltest.Require(t, sqltest.PrioritizeApprovalWork(ctx, s, work.ID))
	first, err := s.Claim(ctx, "first", time.Minute)
	sqltest.Require(t, err)
	sqltest.Require(t, s.Finish(ctx, first, "看过了。", ""))
	messages, err := s.Messages(ctx, session.ID, 20)
	sqltest.Require(t, err)
	id := messages[len(messages)-1].ID
	for _, emoji := range []string{"❤️", "👍"} {
		_, err = s.SetMessageReaction(ctx, session.ID, id, emoji)
		sqltest.Require(t, err)
	}
	var n atomic.Int32
	fixture := httptest.NewServer(http.HandlerFunc(func(out http.ResponseWriter, r *http.Request) {
		var input struct {
			Messages []struct{ Role, Content string }
		}
		if err := sqltest.DecodeModelFixture(r.Body, &input); err != nil || len(input.Messages) == 0 {
			t.Error("invalid fixture input", err)
			http.Error(out, "invalid", 400)
			return
		}
		last := input.Messages[len(input.Messages)-1]
		out.Header().Set("Content-Type", "application/json")
		switch n.Add(1) {
		case 1:
			if !strings.Contains(last.Content, "👍") || strings.Contains(last.Content, "❤️") || !strings.Contains(last.Content, id) || !strings.Contains(last.Content, "reference_only") {
				t.Errorf("missing reaction reference %q", last.Content)
			}
			sqltest.WriteToolCall(out, "react", "chat.react", `{"emoji":"🙌","finish":true}`)
		case 2:
			if last.Role != "user" || strings.Contains(last.Content, "👍") || !strings.Contains(last.Content, "明天") {
				t.Errorf("unexpected continuation %q", last.Content)
			}
			fmt.Fprint(out, `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"好。"}}]}`)
		default:
			t.Error("unexpected model retry")
			http.Error(out, "extra request", 400)
		}
	}))
	defer fixture.Close()
	runtime := sqltest.NewRuntime(s, inference.Config{Endpoint: fixture.URL, Model: "fixture"}, nil, nil, nil, nil)
	child, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { defer close(done); _ = runtime.Run(child) }()
	defer func() { cancel(); <-done }()
	for j, text := range []string{"谢谢啦", "明天再聊"} {
		run, err := s.Submit(ctx, w.Submission{SessionID: session.ID, Text: text})
		sqltest.Require(t, err)
		waitForQuickReplyWork(t, s, ctx, session.ID, run.ID)
		if n.Load() != int32(j+1) {
			t.Fatalf("unexpected model requests %d", n.Load())
		}
		if j == 0 {
			after, err := s.Messages(ctx, session.ID, 20)
			sqltest.Require(t, err)
			sqltest.Require(t, s.ProjectPendingActivities(ctx))
			var count int
			sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT count(*) FROM activity_threads WHERE thread_id=?`, run.ID).Scan(&count))
			if count != 0 {
				t.Fatal("reaction was projected as a task")
			}
			if len(after) != len(messages)+1 {
				t.Fatalf("extra bubble %d", len(after))
			}
			msg := after[len(after)-1]
			if len(msg.Reactions) != 1 || msg.Reactions[0] != (chat.MessageReaction{Actor: "assistant", Emoji: "🙌"}) {
				t.Fatalf("reaction missing %+v", msg)
			}
		}
	}
}

func TestReactionTargetAndRemoval(t *testing.T) {
	s, ctx := sqltest.Database(t)
	session, err := s.CreateSession(ctx, chat.SessionInput{Kind: chat.SessionSideChat})
	sqltest.Require(t, err)
	work, err := s.Submit(ctx, w.Submission{SessionID: session.ID, Text: "消息"})
	sqltest.Require(t, err)
	sqltest.Require(t, sqltest.PrioritizeApprovalWork(ctx, s, work.ID))
	run, err := s.Claim(ctx, "test", time.Minute)
	sqltest.Require(t, err)
	id, err := s.React(ctx, run, "", "💡")
	sqltest.Require(t, err)
	for _, emoji := range []string{"👍", "👍", ""} {
		_, err = s.React(ctx, run, id, emoji)
		sqltest.Require(t, err)
	}
	if _, err = s.React(ctx, run, "other", "💡"); err == nil {
		t.Fatal("missing target accepted")
	}
	run.VoiceCallID = "voice"
	if _, err = s.React(ctx, run, id, "💡"); err == nil {
		t.Fatal("voice accepted")
	}
	var changes, active int
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT count(*),(SELECT count(*) FROM message_reactions) FROM chat_events WHERE event_name='message.updated'`).Scan(&changes, &active))
	events, err := s.Events(ctx, session.ID, 0, 100)
	sqltest.Require(t, err)
	var seen int
	for _, event := range events {
		if event.Type != "message.updated" {
			continue
		}
		data := sqltest.EventMessage(t, event)
		if data.ID != id || len(data.Reactions) != 0 {
			t.Fatal("bad reaction event", string(event.Data))
		}
		seen++
	}
	if changes != 3 || active != 0 || seen != 3 {
		t.Fatal(changes, active)
	}
}

func TestBlankAfterReactionIsFinal(t *testing.T) {
	s, ctx := sqltest.Database(t)
	session, err := s.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	var calls atomic.Int32
	fixture := httptest.NewServer(http.HandlerFunc(func(out http.ResponseWriter, r *http.Request) {
		out.Header().Set("Content-Type", "application/json")
		if calls.Add(1) == 1 {
			sqltest.WriteToolCall(out, "react", "chat.react", `{"emoji":"👍"}`)
			return
		}
		fmt.Fprint(out, `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":""}}]}`)
	}))
	defer fixture.Close()
	runtime := sqltest.NewRuntime(s, inference.Config{Endpoint: fixture.URL, Model: "fixture"}, nil, nil, nil, nil)
	child, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { defer close(done); _ = runtime.Run(child) }()
	defer func() { cancel(); <-done }()
	run, err := s.Submit(ctx, w.Submission{SessionID: session.ID, Text: "谢谢啦"})
	sqltest.Require(t, err)
	waitForQuickReplyWork(t, s, ctx, session.ID, run.ID)
	messages, err := s.Messages(ctx, session.ID, 10)
	sqltest.Require(t, err)
	if calls.Load() != 2 || len(messages) != 1 || len(messages[0].Reactions) != 1 {
		t.Fatalf("retry or empty bubble, calls=%d messages=%d", calls.Load(), len(messages))
	}
}
