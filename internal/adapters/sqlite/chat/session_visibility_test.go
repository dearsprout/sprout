package chat_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	chat "github.com/dearsprout/sprout/internal/features/chat/contract"
	memory "github.com/dearsprout/sprout/internal/features/memory/contract"
	work "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/shared/record"
)

func TestSessionVisibilityAndRetainedPrefix(t *testing.T) {
	s, ctx := sqltest.Database(t)
	_, err := s.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	source, err := s.CreateSession(ctx, chat.SessionInput{Kind: chat.SessionApp, Title: "source"})
	sqltest.Require(t, err)
	anchor := record.NewID()
	sqltest.Require(t, s.Write(ctx, func(tx *common.Tx) error {
		return transaction.AppendEventAt(ctx, tx, source.ID, "", "message.created", "visible-prefix", "user", nil, anchor, time.Now())
	}))
	fork, err := s.CreateSession(ctx, chat.SessionInput{Kind: chat.SessionSideChat, Title: "fork", Mode: chat.SessionFork, SourceSessionID: source.ID, SourceMessageID: anchor})
	sqltest.Require(t, err)
	queued, err := s.Submit(ctx, work.Submission{SessionID: source.ID, Text: "owner-only"})
	sqltest.Require(t, err)
	hit, err := s.SearchMessages(ctx, "owner-only", 10)
	sqltest.Require(t, err)
	if len(hit) != 1 {
		t.Fatal(hit)
	}
	sqltest.Require(t, s.DeleteSession(ctx, source.ID))
	sqltest.Require(t, s.DeleteSession(ctx, source.ID))
	var status string
	var raw, visible int
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT status,(SELECT count(*) FROM messages WHERE body='owner-only'),(SELECT count(*) FROM active_messages WHERE body='owner-only') FROM work_items WHERE work_id=?`, queued.ID).Scan(&status, &raw, &visible))
	if status != "cancelled" || raw != 1 || visible != 0 {
		t.Fatal(status, raw, visible)
	}
	apps, err := s.Sessions(ctx, chat.SessionApp)
	sqltest.Require(t, err)
	if len(apps) != 0 {
		t.Fatal(apps)
	}
	rooms, err := s.Sessions(ctx, chat.SessionSideChat)
	sqltest.Require(t, err)
	if len(rooms) != 1 || rooms[0].ID != fork.ID {
		t.Fatal(rooms)
	}
	hit, err = s.SearchMessages(ctx, "owner-only", 10)
	sqltest.Require(t, err)
	if len(hit) != 0 {
		t.Fatal(hit)
	}
	mem, err := s.MemoryMessages(ctx, memory.MemoryWindow{Session: source.ID})
	sqltest.Require(t, err)
	if len(mem) != 0 {
		t.Fatal(mem)
	}
	history, err := s.Messages(ctx, fork.ID, 10)
	sqltest.Require(t, err)
	if len(history) != 1 || history[0].Text != "visible-prefix" {
		t.Fatal(history)
	}
	child, err := s.Submit(ctx, work.Submission{SessionID: fork.ID, Text: "continue"})
	sqltest.Require(t, err)
	model, err := s.HistoryForWork(ctx, child, 10)
	sqltest.Require(t, err)
	text, _ := json.Marshal(model)
	if !strings.Contains(string(text), "visible-prefix") || strings.Contains(string(text), "owner-only") {
		t.Fatalf("wrong model context: %s", text)
	}
}
