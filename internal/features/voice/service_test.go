package voice

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	identitydata "github.com/dearsprout/sprout/internal/features/identity/contract"
	promptdata "github.com/dearsprout/sprout/internal/features/prompts/contract"
	contract "github.com/dearsprout/sprout/internal/features/voice/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

type contextFixture struct {
	messages []chatdata.Message
	snapshot contract.Context
	session  string
}

func (f *contextFixture) CheckVoiceSession(_ context.Context, s string) error {
	if s != f.session {
		return recorderr.ErrNotFound
	}
	return nil
}
func (f *contextFixture) Messages(context.Context, string, int) ([]chatdata.Message, error) {
	return f.messages, nil
}
func (f *contextFixture) BeginVoiceTranscript(_ context.Context, _ contract.Session, s contract.Context) error {
	f.snapshot = s
	return nil
}
func (f *contextFixture) ApplyVoiceTranscript(context.Context, contract.Session, contract.Event) error {
	return nil
}
func (f *contextFixture) EndVoiceTranscript(context.Context, contract.Session) error { return nil }
func (f *contextFixture) ReadContextDocuments() (identitydata.PersonaMarkdown, error) {
	return identitydata.PersonaMarkdown{Identity: "芽芽", Soul: "自然简短", Agents: "校对导出行数", Memory: "喜欢科技"}, nil
}
func TestStickerTextInVoiceContextAndSummary(t *testing.T) {
	id := strings.Repeat("f", 32)
	token := "[[sticker:" + id + "]]"
	f := &contextFixture{session: "s"}
	for i := range 13 {
		f.messages = append(f.messages, chatdata.Message{Seq: int64(i + 1), Role: "assistant", Text: "早安" + token, CreatedAt: time.Now(), Cards: []chatdata.Card{{Kind: "sticker", ID: id, Title: "打招呼"}}})
	}
	s := Service{Store: f}
	h, err := s.history(t.Context(), contract.Session{SessionID: "s"})
	if err != nil || len(h.recent) != 12 || len(h.older.items) != 1 || h.recent[0].Text != "早安[表情包] 打招呼" || !strings.Contains(string(h.older.items[0]), "早安[表情包] 打招呼") || spokenResult("早安"+token) != "早安" {
		t.Fatal(err, h)
	}
}

func TestContextBoundedHistoryAndExplicitSummaryFailure(t *testing.T) {
	f := &contextFixture{session: "s"}
	for i := range 30 {
		f.messages = append(f.messages, chatdata.Message{Seq: int64(i + 1), Role: "user", Text: strings.Repeat("聊天", 3000), CreatedAt: time.Now()})
	}
	f.messages = append(f.messages, chatdata.Message{Seq: 31, Text: "DELETED", Deleted: true}, chatdata.Message{Seq: 32, Text: "STREAMING", Voice: &chatdata.VoiceMessage{Status: "streaming"}})
	called := false
	s := &Service{Store: f, Documents: f, Summarize: func(_ context.Context, raw string) (string, error) {
		called = true
		if !json.Valid([]byte(raw)) || len(raw) > 49000 {
			t.Fatal("broken or unbounded summary input")
		}
		return "", errors.New("offline")
	}}
	got, err := s.Prepare(t.Context(), contract.Session{SessionID: "s", CallID: "c"})
	if err != nil {
		t.Fatal(err)
	}
	if called || got.RefreshSummary == nil || !strings.Contains(got.Instructions, `"agents":"校对导出行数"`) || strings.Contains(got.Instructions, `"summaryUnavailable":true`) || strings.Contains(got.Instructions, "DELETED") || strings.Contains(got.Instructions, "STREAMING") || got.Revision == "" || len(got.Instructions) > 135000 {
		t.Fatal("bad context")
	}
	if updated := got.RefreshSummary(t.Context()); !called || !strings.Contains(updated, `"summaryUnavailable":true`) || strings.Contains(updated, "earlierSummary") {
		t.Fatal("failed refresh did not mark history unavailable")
	}
	if _, err = s.Prepare(t.Context(), contract.Session{SessionID: "foreign"}); !errors.Is(err, recorderr.ErrNotFound) {
		t.Fatal(err)
	}
}
func TestContextUpdatesSkipOwnTranscriptAndRetainCursorAtPartial(t *testing.T) {
	f := &contextFixture{session: "s", messages: []chatdata.Message{{Seq: 1, Text: "own", Voice: &chatdata.VoiceMessage{CallID: "c", Status: "completed"}}, {Seq: 2, Text: "published"}, {Seq: 3, Text: "partial", Voice: &chatdata.VoiceMessage{Status: "streaming"}}, {Seq: 4, Text: "later"}}}
	s := Service{Store: f}
	out, next, err := s.Updates(t.Context(), contract.Session{SessionID: "s", CallID: "c"}, 0)
	if err != nil || len(out) != 1 || !strings.Contains(string(out[0]), `"text":"published"`) || next != 2 {
		t.Fatalf("%+v %d %v", out, next, err)
	}
}

func (f *contextFixture) appendMessages(n int) {
	for range n {
		seq := int64(len(f.messages) + 1)
		f.messages = append(f.messages, chatdata.Message{Seq: seq, Role: "user", Text: fmt.Sprintf("chat-%d", seq), CreatedAt: time.Now()})
	}
}

func TestSummaryCacheTracksOnlyCoveredHistoryAndPrompt(t *testing.T) {
	f := &contextFixture{session: "s"}
	f.appendMessages(15)
	calls := 0
	s := Service{Store: f, Documents: f, Summarize: func(ctx context.Context, raw string) (string, error) {
		calls++
		if ctx.Err() != nil || promptdata.Resolve(ctx, "voice/history-summary") != "p1" || strings.Contains(raw, "chat-5") {
			t.Fatal("lost captured prompt or included recent messages")
		}
		return fmt.Sprintf("result-%d", calls), nil
	}}
	prepare := func(prompt string) contract.Context {
		t.Helper()
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		ctx = promptdata.WithLookup(ctx, func(id string) (string, bool) {
			if id == "voice/history-summary" {
				return prompt, true
			}
			return promptdata.Block(id), true
		})
		got, err := s.Prepare(ctx, contract.Session{SessionID: f.session, CallID: "c"})
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	first := prepare("p1")
	if first.RefreshSummary == nil || first.ThroughSeq != 15 || first.SummaryThroughSeq != 0 ||
		strings.Contains(first.Instructions, "chat-3") || strings.Count(first.Instructions, "chat-") != 12 || calls != 0 {
		t.Fatal("cold start used more than the 12 recent messages or blocked on a model")
	}
	if !strings.Contains(first.RefreshSummary(t.Context()), "result-1") {
		t.Fatal("missing summary refresh")
	}
	hit := prepare("p1")
	if hit.RefreshSummary != nil || hit.SummaryThroughSeq != 3 || !strings.Contains(hit.Instructions, "result-1") {
		t.Fatal("unchanged input missed cache")
	}
	f.appendMessages(1)
	stale := prepare("p1")
	if stale.RefreshSummary == nil || stale.SummaryThroughSeq != 3 || !strings.Contains(stale.Instructions, "result-1") ||
		!strings.Contains(stale.RefreshSummary(t.Context()), "result-2") || prepare("p1").SummaryThroughSeq != 4 {
		t.Fatal("previous valid prefix was not refreshed")
	}
	f.session = "other"
	if prepare("p1").SummaryThroughSeq != 0 {
		t.Fatal("cache crossed sessions")
	}
	f.session = "s"
	if prepare("p2").SummaryThroughSeq != 0 {
		t.Fatal("old summary survived changed prompt")
	}
	f.messages[0].Deleted = true
	if prepare("p1").SummaryThroughSeq != 0 {
		t.Fatal("summary retained a deleted message")
	}
	f.messages[0].Deleted = false
	f.messages[0].CreatedAt = time.Now().Add(-49 * time.Hour)
	if prepare("p1").SummaryThroughSeq != 0 {
		t.Fatal("summary retained expired history")
	}
	for i := range 4 {
		f.messages[i].CreatedAt = time.Now().Add(-49 * time.Hour)
	}
	if got := prepare("p1"); got.RefreshSummary != nil || got.SummaryThroughSeq != 0 || calls != 2 {
		t.Fatal("empty history should not generate a summary")
	}
}

func TestHangupRefreshSharedWithRedial(t *testing.T) {
	f := &contextFixture{session: "s"}
	f.appendMessages(12)
	call := contract.Session{SessionID: "s", CallID: "first"}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	started, release, finished := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	s := Service{Store: f, Documents: f, Summarize: func(ctx context.Context, raw string) (string, error) {
		if calls.Add(1) == 1 {
			close(started)
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-release:
			return "warmed", nil
		}
	}}
	s.WarmSummary(ctx, call, 12)
	f.appendMessages(2)
	go func() { defer close(finished); s.WarmSummary(ctx, call, 12) }()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("hangup refresh did not start")
	}
	call.CallID = "redial"
	next, err := s.Prepare(ctx, call)
	if err != nil || next.RefreshSummary == nil || strings.Contains(next.Instructions, "warmed") {
		t.Fatal("redial did not start before warmup", err)
	}
	close(release)
	if !strings.Contains(next.RefreshSummary(ctx), "warmed") {
		t.Fatal("redial did not receive summary")
	}
	<-finished
	s.WarmSummary(ctx, call, 12)
	got, err := s.Prepare(ctx, call)
	if err != nil || got.SummaryThroughSeq != 2 || got.RefreshSummary != nil || calls.Load() != 1 {
		t.Fatal("duplicate refresh or cache miss", calls.Load(), err)
	}
}
