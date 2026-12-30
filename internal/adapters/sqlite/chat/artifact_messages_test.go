package chat_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	fileexec "github.com/dearsprout/sprout/internal/adapters/exec/files"
	inference "github.com/dearsprout/sprout/internal/adapters/model"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	tools "github.com/dearsprout/sprout/internal/bootstrap/tools"
	chat "github.com/dearsprout/sprout/internal/features/chat/contract"
	memorydata "github.com/dearsprout/sprout/internal/features/memory/contract"
	work "github.com/dearsprout/sprout/internal/features/work/contract"
)

func TestOnlyArtifactReplyAndQuote(t *testing.T) {
	s, ctx := sqltest.Database(t)
	session, err := s.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	home := t.TempDir()
	files, err := fileexec.Open(home, t.TempDir(), nil)
	sqltest.Require(t, err)
	defer files.Close()
	sqltest.Require(t, os.WriteFile(filepath.Join(home, "notes.pdf"), []byte("%PDF-1.7\n"), 0600))
	var attempts atomic.Int32
	model := httptest.NewServer(http.HandlerFunc(func(out http.ResponseWriter, r *http.Request) {
		if attempts.Add(1) == 1 {
			sqltest.WriteToolCall(out, "send", "artifact.present", `{"path":"notes.pdf"}`)
			return
		}
		fmt.Fprint(out, `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":""}}]}`)
	}))
	defer model.Close()
	rt := sqltest.NewRuntime(s, inference.Config{Endpoint: model.URL, Model: "fixture"}, nil, nil, nil, nil, tools.WithWorkspaceFiles(files))
	child, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- rt.Run(child) }()
	defer cancel()
	w, err := s.Submit(ctx, work.Submission{ID: "voice-card", SessionID: session.ID, Text: "发一下文件"})
	sqltest.Require(t, err)
	waitForQuickReplyWork(t, s, ctx, session.ID, w.ID)
	cancel()
	sqltest.Require(t, <-done)
	list, err := s.Messages(ctx, session.ID, 10)
	sqltest.Require(t, err)
	if attempts.Load() != 2 || len(list) != 2 || list[1].Text != "" || len(list[1].Attachments) != 1 {
		t.Fatal(attempts.Load(), list)
	}
	card := list[1]
	const label = "[文件] notes.pdf"
	sessions, err := s.Sessions(ctx, chat.SessionChat)
	sqltest.Require(t, err)
	if len(sessions) != 1 || sessions[0].LastMessage.Text != label {
		t.Fatal(sessions)
	}
	memory, err := s.MemoryMessages(ctx, memorydata.MemoryWindow{Session: session.ID})
	sqltest.Require(t, err)
	if len(memory) != 2 || memory[1].Text != label {
		t.Fatal(memory)
	}
	spoken, err := s.SpeechReply(ctx, session.ID, w.ID)
	sqltest.Require(t, err)
	if spoken.Result != label {
		t.Fatal(spoken.Result)
	}
	r, err := s.SetMessageReaction(ctx, session.ID, card.ID, "👍")
	sqltest.Require(t, err)
	if len(r) != 1 {
		t.Fatal(r)
	}
	reply, err := s.Submit(ctx, work.Submission{SessionID: session.ID, Text: "改第二段", ReplyTo: &chat.ReplyInput{MessageID: card.ID}})
	sqltest.Require(t, err)
	ref, body, err := s.MessageReplyContext(ctx, reply)
	sqltest.Require(t, err)
	if ref.Summary != label || !strings.Contains(body, "artifact:"+card.Attachments[0].ID) || ref.ReplyImage != nil {
		t.Fatal(ref, body)
	}
	history, err := s.HistoryForWork(ctx, reply, 10)
	sqltest.Require(t, err)
	items := work.ConversationHistory(history)
	if len(items) < 2 || !strings.Contains(items[1].Text(), card.Attachments[0].ID) || !strings.Contains(items[1].Text(), label) {
		t.Fatal(items)
	}
}
