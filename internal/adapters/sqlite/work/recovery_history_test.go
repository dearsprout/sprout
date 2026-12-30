package work_test

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"testing"
	"time"

	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/job"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func TestCatalogAndWorkRecovery(t *testing.T) {
	s, ctx := sqltest.Database(t)
	var tables, columns int
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_schema WHERE type='table' AND name NOT LIKE 'sqlite_%'`).Scan(&tables))
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_schema s,pragma_table_xinfo(s.name) p WHERE s.type='table' AND s.name NOT LIKE 'sqlite_%'`).Scan(&columns))
	if tables != 152 || columns != 1128 {
		t.Fatalf("incomplete catalog tables=%d columns=%d", tables, columns)
	}

	session, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "test"})
	sqltest.Require(t, err)
	input := workdata.Submission{ID: recorderr.NewID(), SessionID: session.ID, Text: "first"}
	first, err := s.Submit(ctx, input)
	sqltest.Require(t, err)
	if first.ID != input.ID || first.State != "queued" {
		t.Fatalf("submission = %+v", first)
	}
	_, err = s.Submit(ctx, input)
	sqltest.Require(t, err)
	future, err := s.Submit(ctx, workdata.Submission{SessionID: session.ID, Text: "later"})
	sqltest.Require(t, err)
	first, err = s.Claim(ctx, "worker-1", time.Minute)
	sqltest.Require(t, err)
	if first.ID != input.ID {
		t.Fatalf("claimed %s before %s", first.ID, input.ID)
	}
	_, err = s.Claim(ctx, "worker-2", time.Minute)
	if !errors.Is(err, job.ErrNoWork) {
		t.Fatalf("same agent claimed out of order: %v", err)
	}
	sqltest.Require(t, sqltest.CommitFixture(s, ctx, first, json.RawMessage(`{"rounds":2}`)))
	sqltest.Require(t, s.RecordWorkFailure(ctx, first))

	// Model process termination without waiting for the lease duration.
	_, err = s.Pool.ExecContext(ctx, "UPDATE work_executions SET lease_expires_at=(strftime('%Y-%m-%d %H:%M:%f', 'now', '-1 second') || '000000+00:00') WHERE work_id=?1", first.ID)
	sqltest.Require(t, err)
	resumed, err := s.Claim(ctx, "worker-2", time.Minute)
	sqltest.Require(t, err)
	if err := s.RecordWorkFailure(ctx, first); !errors.Is(err, job.ErrLease) {
		t.Fatalf("old owner recorded a failure: %v", err)
	}
	if resumed.ID != first.ID || resumed.Generation != first.Generation+1 || resumed.Failures != 1 || resumed.Resume.Cursor.Steps != 2 {
		t.Fatalf("resumed = %+v", resumed)
	}
	if err := s.Finish(ctx, first, "stale result", ""); !errors.Is(err, job.ErrLease) {
		t.Fatalf("stale generation finished: %v", err)
	}
	sqltest.Require(t, s.Finish(ctx, resumed, "reply", ""))
	second, err := s.Claim(ctx, "worker-2", time.Minute)
	sqltest.Require(t, err)
	if second.ID != future.ID {
		t.Fatalf("second claim = %+v", second)
	}
	history, err := s.HistoryForWork(ctx, second, 20)
	sqltest.Require(t, err)
	if len(history) != 2 || history[0].Text != "first" || history[1].Text != "reply" {
		t.Fatalf("history = %+v", history)
	}
	sqltest.Require(t, s.CancelWork(ctx, second.ID))
	if err := s.Finish(ctx, second, "cancelled result", ""); !errors.Is(err, job.ErrLease) {
		t.Fatalf("cancelled generation finished: %v", err)
	}
	all, err := s.Events(ctx, session.ID, 0, 100)
	sqltest.Require(t, err)
	if len(all) < 7 || all[len(all)-1].Type != "work.cancelled" {
		t.Fatalf("events = %+v", all)
	}
	tail, err := s.Events(ctx, session.ID, all[len(all)-2].Seq, 100)
	sqltest.Require(t, err)
	if len(tail) != 1 || tail[0].Type != "work.cancelled" {
		t.Fatalf("resume tail = %+v", tail)
	}
}

func TestHistoryForWorkKeepsInterruptedUserInput(t *testing.T) {
	s, ctx := sqltest.Database(t)
	session, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "continue interrupted work"})
	sqltest.Require(t, err)
	failed, err := s.Submit(ctx, workdata.Submission{SessionID: session.ID, Text: "first request"})
	sqltest.Require(t, err)
	cancelled, err := s.Submit(ctx, workdata.Submission{SessionID: session.ID, Text: "second request"})
	sqltest.Require(t, err)
	current, err := s.Submit(ctx, workdata.Submission{SessionID: session.ID, Text: "continue"})
	sqltest.Require(t, err)
	_, err = s.Submit(ctx, workdata.Submission{SessionID: session.ID, Text: "future request"})
	sqltest.Require(t, err)
	claimed, err := s.Claim(ctx, "worker", time.Minute)
	sqltest.Require(t, err)
	if claimed.ID != failed.ID {
		t.Fatalf("unexpected claim %+v", claimed)
	}
	sqltest.Require(t, s.Finish(ctx, claimed, "", "execution failed"))
	sqltest.Require(t, s.CancelWork(ctx, cancelled.ID))
	history, err := s.HistoryForWork(ctx, current, 20)
	sqltest.Require(t, err)
	if len(history) != 2 || history[0].Text != "first request" || history[0].TurnState != "failed" ||
		history[1].Text != "second request" || history[1].TurnState != "cancelled" {
		t.Fatalf("history = %+v", history)
	}
	sqltest.Require(t, s.CancelWork(ctx, current.ID))
	remaining, err := s.Claim(ctx, "worker", time.Minute)
	sqltest.Require(t, err)
	sqltest.Require(t, s.CancelWork(ctx, remaining.ID))
}

func TestToolCheckpointProjection(t *testing.T) {
	s, ctx := sqltest.Database(t)
	session, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "tool trace"})
	sqltest.Require(t, err)
	_, err = s.Submit(ctx, workdata.Submission{SessionID: session.ID, Text: "task"})
	sqltest.Require(t, err)
	w, err := s.Claim(ctx, "trace-worker", time.Minute)
	sqltest.Require(t, err)
	raw := json.RawMessage(`{"rounds":1,"toolInFlight":"call1","pending":[{"id":"call1","name":"cron.create","arguments":"{}"}]}`)
	sqltest.Require(t, sqltest.CommitFixture(s, ctx, w, raw))
	sqltest.Require(t, sqltest.CommitFixture(s, ctx, w, raw))
	data, err := json.Marshal(map[string]any{"messages": []agent.Item{agent.ToolResult("call1", 1, "completed", `{"queued":true}`)}})
	sqltest.Require(t, err)
	sqltest.Require(t, sqltest.CommitFixture(s, ctx, w, data))
	sqltest.Require(t, sqltest.CommitFixture(s, ctx, w, data))
	var calls, receipts int
	digest := workdata.ToolExecutionDigest(w.ID, "call1", 1)
	id := hex.EncodeToString(digest[:])
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, "SELECT count(*) FROM tool_calls WHERE tool_execution_id=?1 AND status='completed'", id).Scan(&calls))
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, "SELECT count(*) FROM tool_outputs WHERE tool_execution_id=?1", id).Scan(&receipts))
	if calls != 1 || receipts != 1 {
		t.Fatalf("tool calls=%d receipts=%d", calls, receipts)
	}
	sqltest.Require(t, s.Finish(ctx, w, "done", ""))
}

func TestHistoryProjectsOnlyPublishedRunFinal(t *testing.T) {
	s, ctx := sqltest.Database(t)
	room, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "projection"})
	sqltest.Require(t, err)
	for _, turn := range []struct{ draft, public string }{{"accepted", "accepted"}, {"private draft", "published edit"}} {
		_, err = s.Submit(ctx, workdata.Submission{SessionID: room.ID, Text: "question"})
		sqltest.Require(t, err)
		w, err := s.Claim(ctx, "projection", time.Minute)
		sqltest.Require(t, err)
		body, err := json.Marshal(map[string]any{"messages": []agent.Item{agent.Text("user", "question")}, "final": turn.draft})
		sqltest.Require(t, err)
		sqltest.Require(t, sqltest.CommitFixture(s, ctx, w, body))
		sqltest.Require(t, s.Finish(ctx, w, turn.public, ""))
	}
	// Simulate a stale UI projection without touching the publication event.
	_, err = s.Pool.ExecContext(ctx, "UPDATE messages SET body='stale UI text' WHERE body='accepted'")
	sqltest.Require(t, err)
	_, err = s.Submit(ctx, workdata.Submission{SessionID: room.ID, Text: "next"})
	sqltest.Require(t, err)
	next, err := s.Claim(ctx, "projection", time.Minute)
	sqltest.Require(t, err)
	got, err := s.HistoryForWork(ctx, next, 10)
	sqltest.Require(t, err)
	if len(got) != 4 || got[1].Text != "accepted" || got[3].Text != "published edit" {
		t.Fatalf("history = %#v", got)
	}
}
