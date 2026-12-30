package voice_test

import (
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"

	sqlite "github.com/dearsprout/sprout/internal/adapters/sqlite"
	voicestore "github.com/dearsprout/sprout/internal/adapters/sqlite/voice"
	"github.com/dearsprout/sprout/internal/bootstrap/policies"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	voice "github.com/dearsprout/sprout/internal/features/voice/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func TestVoiceTranscriptPersistenceIsolationAndResume(t *testing.T) {
	s, ctx := sqltest.Database(t)
	session, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "voice"})
	sqltest.Require(t, err)
	c := voice.Session{SessionID: session.ID, CallID: recorderr.NewID()}
	sqltest.Require(t, s.BeginVoiceTranscript(ctx, c, voice.Context{Instructions: "private context"}))
	events := []voice.Event{{ID: "u1", Type: "user.final", ItemID: "u", Text: "你好"}, {ID: "a1", Type: "assistant.delta", ItemID: "a", ResponseID: "r", Text: "你好"}, {ID: "a2", Type: "assistant.delta", ItemID: "a", ResponseID: "r", Text: "呀"}}
	var after int64
	for i, e := range events {
		sqltest.Require(t, s.ApplyVoiceTranscript(ctx, c, e))
		changes, err := s.Events(ctx, session.ID, after, 100)
		sqltest.Require(t, err)
		want := []string{"message.created", "message.created", "message.updated"}[i]
		if len(changes) != 1 || changes[0].Type != want {
			t.Fatalf("%s: %+v", e.Type, changes)
		}
		got := sqltest.EventMessage(t, changes[0])
		if got.Voice == nil || int(got.Voice.Revision) != []int{1, 1, 2}[i] {
			t.Fatalf("voice revision %+v", got.Voice)
		}
		after = changes[0].Seq
	}
	sqltest.Require(t, s.ApplyVoiceTranscript(ctx, c, events[2]))
	messages, err := s.Messages(ctx, session.ID, 100)
	sqltest.Require(t, err)
	if len(messages) != 2 || messages[1].Text != "你好呀" || messages[1].Voice.Status != "streaming" {
		t.Fatalf("messages %+v", messages)
	}
	id, seq := messages[1].ID, messages[1].Seq
	sqltest.Require(t, s.ApplyVoiceTranscript(ctx, c, voice.Event{ID: "a3", Type: "assistant.final", ItemID: "a", ResponseID: "r", Text: "你好呀。"}))
	sqltest.Require(t, s.ApplyVoiceTranscript(ctx, c, voice.Event{ID: "late", Type: "assistant.delta", ItemID: "a", ResponseID: "r", Text: "BAD"}))
	sqltest.Require(t, s.ApplyVoiceTranscript(ctx, c, voice.Event{ID: "cancel", Type: "interrupt", ResponseID: "r"}))
	messages, err = s.MessagesAround(ctx, session.ID, id, 20)
	sqltest.Require(t, err)
	if len(messages) != 2 || messages[1].ID != id || messages[1].Seq != seq || messages[1].Text != "你好呀。" || messages[1].Voice.Status != "interrupted" {
		t.Fatalf("final %+v", messages)
	}
	var work int
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT count(*) FROM work_items WHERE session_id=?`, session.ID).Scan(&work))
	if work != 0 {
		t.Fatal("voice transcription submitted duplicate work")
	}
	stream, err := s.Events(ctx, session.ID, seq, 100)
	sqltest.Require(t, err)
	found := false
	for _, e := range stream {
		if e.Type == "message.updated" {
			var m chatdata.Message
			sqltest.Require(t, json.Unmarshal(e.Data, &m))
			if m.ID == id && m.Voice.Status == "interrupted" {
				found = true
			}
		}
	}
	if !found {
		t.Fatal("no final projected event")
	}
	other, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "other"})
	sqltest.Require(t, err)
	wrong := c
	wrong.SessionID = other.ID
	if err = s.ApplyVoiceTranscript(ctx, wrong, events[0]); !errors.Is(err, recorderr.ErrNotFound) {
		t.Fatalf("cross session %v", err)
	}
	sqltest.Require(t, s.DeleteMessage(ctx, session.ID, messages[0].ID))
	sqltest.Require(t, s.ApplyVoiceTranscript(ctx, c, voice.Event{ID: "resurrect", Type: "user.final", ItemID: "u", Text: "BAD"}))
	stream, err = s.Events(ctx, session.ID, 0, 100)
	sqltest.Require(t, err)
	for _, e := range stream {
		if msg := sqltest.EventMessage(t, e); msg.ID == messages[0].ID && (!msg.Deleted || msg.Text != "" || msg.Voice != nil) {
			t.Fatal("deleted voice content leaked in replay")
		}
	}
	sqltest.Require(t, s.EndVoiceTranscript(ctx, c))
	if err = s.ApplyVoiceTranscript(ctx, c, events[0]); !errors.Is(err, recorderr.ErrConflict) {
		t.Fatal(err)
	}
}

func TestVoiceTranscriptRecovery(t *testing.T) {
	s, ctx := sqltest.Database(t)
	session, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "voice"})
	sqltest.Require(t, err)
	c := voice.Session{SessionID: session.ID, CallID: recorderr.NewID()}
	sqltest.Require(t, s.BeginVoiceTranscript(ctx, c, voice.Context{}))
	sqltest.Require(t, s.ApplyVoiceTranscript(ctx, c, voice.Event{ID: "1", Type: "assistant.delta", ItemID: "a", ResponseID: "r", Text: "部分"}))
	sqltest.Require(t, s.RecoverVoiceTranscripts(ctx))
	sqltest.Require(t, s.RecoverVoiceTranscripts(ctx))
	m, err := s.Messages(ctx, session.ID, 100)
	sqltest.Require(t, err)
	if len(m) != 1 || m[0].Voice.Status != "interrupted" {
		t.Fatalf("recovery %+v", m)
	}
}

func TestVoiceTaskBindsRecognizedTurnAndSurvivesHangup(t *testing.T) {
	s, ctx := sqltest.Database(t)
	session, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "voice"})
	sqltest.Require(t, err)
	c := voice.Session{SessionID: session.ID, CallID: recorderr.NewID()}
	sqltest.Require(t, s.BeginVoiceTranscript(ctx, c, voice.Context{}))
	if _, err = s.SubmitVoiceTask(ctx, c, "tool", "u", "查天气"); !errors.Is(err, recorderr.ErrNotFound) {
		t.Fatal(err)
	}
	sqltest.Require(t, s.ApplyVoiceTranscript(ctx, c, voice.Event{ID: "asr", Type: "user.final", ItemID: "u", Text: "帮我查天气"}))
	id, err := s.SubmitVoiceTask(ctx, c, "tool", "u", "查天气")
	sqltest.Require(t, err)
	same, err := s.SubmitVoiceTask(ctx, c, "tool", "u", "查天气")
	sqltest.Require(t, err)
	if same != id {
		t.Fatal("duplicate work")
	}
	if _, err = s.SubmitVoiceTask(ctx, c, "tool", "u", "删除文件"); !errors.Is(err, recorderr.ErrConflict) {
		t.Fatal(err)
	}
	w := sqltest.ClaimDelegationFixture(t, s, ctx, id)
	if w.VoiceCallID != c.CallID || w.BackgroundSilent {
		t.Fatalf("lost voice foreground authority %+v", w)
	}
	history, err := s.HistoryForWork(ctx, w, 100)
	sqltest.Require(t, err)
	if len(history) != 1 || history[0].Text != "帮我查天气" {
		t.Fatalf("history %+v", history)
	}
	sqltest.Require(t, s.EndVoiceTranscript(ctx, c))
	sqltest.Require(t, s.Finish(ctx, w, "已查到天气", ""))
	result, err := s.VoiceTaskResult(ctx, c, id)
	sqltest.Require(t, err)
	if result.Status != "completed" || result.Text != "已查到天气" {
		t.Fatalf("result %+v", result)
	}
	messages, err := s.Messages(ctx, session.ID, 100)
	sqltest.Require(t, err)
	if len(messages) != 2 || messages[0].Text != "帮我查天气" || messages[1].Text != "已查到天气" {
		t.Fatalf("messages %+v", messages)
	}
}

func TestVoiceTaskWaitsForDelegatedPublication(t *testing.T) {
	s, ctx := sqltest.Database(t)
	session, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "voice"})
	sqltest.Require(t, err)
	c := voice.Session{SessionID: session.ID, CallID: recorderr.NewID()}
	sqltest.Require(t, s.BeginVoiceTranscript(ctx, c, voice.Context{}))
	sqltest.Require(t, s.ApplyVoiceTranscript(ctx, c, voice.Event{ID: "asr", Type: "user.final", ItemID: "u", Text: "查新闻"}))
	id, err := s.SubmitVoiceTask(ctx, c, "tool", "u", "查新闻")
	sqltest.Require(t, err)
	parent := sqltest.ClaimDelegationFixture(t, s, ctx, id)
	child, err := sqltest.SubmitDelegation(s, ctx, parent, workdata.Submission{ID: recorderr.NewID(), SessionID: session.ID, ParentID: id, Kind: "subagent", Text: "研究新闻"})
	sqltest.Require(t, err)
	child = sqltest.ClaimDelegationFixture(t, s, ctx, child.ID)
	sqltest.Require(t, s.Finish(ctx, parent, "正在查", ""))
	result, err := s.VoiceTaskResult(ctx, c, id)
	sqltest.Require(t, err)
	if result.Status != "running" {
		t.Fatalf("ack treated as result %+v", result)
	}
	sqltest.Require(t, s.Finish(ctx, child, "研究资料", ""))
	next := sqltest.AssertDelegationCount(t, s, ctx, id, 1)
	if next.VoiceCallID != c.CallID {
		t.Fatalf("lost call binding %+v", next)
	}
	next = sqltest.ClaimDelegationFixture(t, s, ctx, next.ID)
	sqltest.Require(t, s.Finish(ctx, next, "最终汇总", ""))
	result, err = s.VoiceTaskResult(ctx, c, id)
	sqltest.Require(t, err)
	if result.Status != "completed" || result.Text != "最终汇总" {
		t.Fatalf("bad publication %+v", result)
	}
	other, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "foreign"})
	sqltest.Require(t, err)
	if _, err = s.VoiceTaskResult(ctx, voice.Session{SessionID: other.ID, CallID: c.CallID}, id); !errors.Is(err, recorderr.ErrNotFound) {
		t.Fatal(err)
	}
}

func TestVoicePendingReleaseAndLateASR(t *testing.T) {
	for _, release := range []string{"user.failed", "user.timeout", "user.final"} {
		t.Run(release, func(t *testing.T) {
			s, ctx := sqltest.Database(t)
			session, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "late ASR"})
			sqltest.Require(t, err)
			c := voice.Session{SessionID: session.ID, CallID: recorderr.NewID()}
			sqltest.Require(t, s.BeginVoiceTranscript(ctx, c, voice.Context{}))
			apply := func(e voice.Event) { t.Helper(); sqltest.Require(t, s.ApplyVoiceTranscript(ctx, c, e)) }
			delta := voice.Event{ID: "d1", Type: "assistant.delta", UserItemID: "u", ResponseID: "r", ItemID: "a", Text: "第一段"}
			apply(delta)
			apply(delta)
			apply(voice.Event{Type: release, ItemID: "u", Text: "  "})
			apply(voice.Event{ID: "d2", Type: "assistant.delta", UserItemID: "u", ResponseID: "r", ItemID: "a", Text: "第二段"})
			apply(voice.Event{Type: "response.completed", ResponseID: "r"})
			before, err := s.Messages(ctx, c.SessionID, 10)
			sqltest.Require(t, err)
			if len(before) != 1 || before[0].Text != "第一段第二段" || before[0].Voice.Status != "completed" {
				t.Fatalf("release %+v", before)
			}
			stream, err := s.Events(ctx, c.SessionID, 0, 100)
			sqltest.Require(t, err)
			cursor := stream[len(stream)-1].Seq
			apply(voice.Event{Type: "user.final", ItemID: "u", Text: "迟到的文字"})
			m, err := s.Messages(ctx, c.SessionID, 10)
			sqltest.Require(t, err)
			if len(m) != 2 || m[0].Text != "迟到的文字" || m[0].Seq >= m[1].Seq || m[1].Seq != before[0].Seq || m[1].ID != before[0].ID {
				t.Fatalf("late ASR %+v", m)
			}
			stream, err = s.Events(ctx, c.SessionID, cursor, 100)
			sqltest.Require(t, err)
			var late chatdata.Message
			if len(stream) != 1 || stream[0].Type != "message.created" || json.Unmarshal(stream[0].Data, &late) != nil || late.Seq != m[0].Seq || late.Text != m[0].Text {
				t.Fatalf("missed late user after cursor %+v", stream)
			}
		})
	}
}

func TestVoicePendingTerminalAndRecovery(t *testing.T) {
	for _, end := range []string{"interrupt", "hangup", "restart"} {
		t.Run(end, func(t *testing.T) {
			s, ctx := sqltest.Database(t)
			session, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "pending"})
			sqltest.Require(t, err)
			c := voice.Session{SessionID: session.ID, CallID: recorderr.NewID()}
			sqltest.Require(t, s.BeginVoiceTranscript(ctx, c, voice.Context{}))
			for _, event := range []voice.Event{
				{Type: "assistant.delta", UserItemID: "u1", ItemID: "a1", ResponseID: "r1", Text: "保留"},
				{Type: "assistant.delta", UserItemID: "u2", ItemID: "a2", ResponseID: "r2", Text: "另一轮"},
				{Type: "response.completed", ResponseID: "r2"},
			} {
				sqltest.Require(t, s.ApplyVoiceTranscript(ctx, c, event))
			}
			m, err := s.Messages(ctx, c.SessionID, 100)
			sqltest.Require(t, err)
			if len(m) != 0 {
				t.Fatalf("premature publication %+v", m)
			}
			if end == "interrupt" {
				sqltest.Require(t, s.ApplyVoiceTranscript(ctx, c, voice.Event{Type: "interrupt", ResponseID: "r1"}))
				sqltest.Require(t, s.ApplyVoiceTranscript(ctx, c, voice.Event{Type: "response.completed", ResponseID: "r1"}))
				sqltest.Require(t, s.ApplyVoiceTranscript(ctx, c, voice.Event{Type: "user.final", ItemID: "u1", Text: "第一轮"}))
				m, err = s.Messages(ctx, c.SessionID, 100)
				sqltest.Require(t, err)
				if len(m) != 2 || m[0].Role != "user" || m[1].Voice.Status != "interrupted" {
					t.Fatalf("interrupt released wrong turn %+v", m)
				}
			}
			if end == "restart" {
				s.Close()
				s, err = sqlite.Open(ctx, os.Getenv("SPROUT_TEST_DATABASE_PATH"), policies.New())
				sqltest.Require(t, err)
				defer s.Close()
				sqltest.Require(t, s.Migrate(ctx))
				sqltest.Require(t, s.RecoverVoiceTranscripts(ctx))
			} else {
				sqltest.Require(t, s.EndVoiceTranscript(ctx, c))
			}
			sqltest.Require(t, s.RecoverVoiceTranscripts(ctx))
			m, err = s.Messages(ctx, c.SessionID, 100)
			sqltest.Require(t, err)
			if end == "interrupt" {
				m = m[1:]
			}
			if len(m) != 2 || m[0].Text != "保留" || m[0].Voice.Status != "interrupted" || m[1].Text != "另一轮" || m[1].Voice.Status != "completed" {
				t.Fatalf("settled %+v", m)
			}
			var left int
			sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM voice_pending_events)+(SELECT count(*) FROM voice_inputs)`).Scan(&left))
			if left != 0 {
				t.Fatal("live state left after end")
			}
		})
	}
}

func TestVoicePendingRejectsUnrecoverableDelta(t *testing.T) {
	s, ctx := sqltest.Database(t)
	session, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "replay limit"})
	sqltest.Require(t, err)
	c := voice.Session{SessionID: session.ID, CallID: recorderr.NewID()}
	sqltest.Require(t, s.BeginVoiceTranscript(ctx, c, voice.Context{}))
	e := voice.Event{Type: "assistant.delta", UserItemID: "u", ResponseID: "r", ItemID: "a", Text: strings.Repeat("字", voicestore.MaxVoiceTextBytes/3)}
	sqltest.Require(t, s.ApplyVoiceTranscript(ctx, c, e))
	if err := s.ApplyVoiceTranscript(ctx, c, e); !errors.Is(err, recorderr.ErrInvalid) {
		t.Fatalf("invalid pending stream accepted: %v", err)
	}
	sqltest.Require(t, s.RecoverVoiceTranscripts(ctx))
	m, err := s.Messages(ctx, c.SessionID, 10)
	sqltest.Require(t, err)
	if len(m) != 1 || m[0].Text != e.Text {
		t.Fatal("valid prefix lost")
	}
}
