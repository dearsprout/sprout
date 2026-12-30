package process_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	sqlite "github.com/dearsprout/sprout/internal/adapters/sqlite"
	"github.com/dearsprout/sprout/internal/bootstrap/policies"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	toolspkg "github.com/dearsprout/sprout/internal/bootstrap/tools"
	execcontract "github.com/dearsprout/sprout/internal/capabilities/sandbox/exec"
	hostport "github.com/dearsprout/sprout/internal/capabilities/sandbox/host"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	processrun "github.com/dearsprout/sprout/internal/features/process"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func TestProcessToolReplyRestartAndDelivery(t *testing.T) {
	for _, mode := range []string{"foreground", "background", "missing-reply"} {
		t.Run(mode, func(t *testing.T) {
			s, ctx := sqltest.Database(t)
			session, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "reply recovery"})
			sqltest.Require(t, err)
			work, owner, call := admittedProcessFixture(t, s, session.ID)
			full := completionFor(owner)
			full.Result.Stdout = strings.Repeat("私", 16000) + "\x00end"
			tail, chars := "measured terminal tail", 16004
			full.Result.OutputTail, full.Result.OutputChars = &tail, &chars
			first := full
			if mode == "background" {
				first.Result.Status = "running"
				first.Result.ExitCode = nil
				first.Result.Stdout = "started"
			}
			if mode != "missing-reply" {
				sqltest.Require(t, s.CommitProcessReply(ctx, first))
				sqltest.Require(t, s.CommitProcessReply(ctx, first))
				if mode == "foreground" {
					changedTail := first
					changedTail.Result.Stdout += "different beyond the tool budget"
					if !errors.Is(s.CommitProcessReply(ctx, changedTail), recorderr.ErrConflict) {
						t.Fatal("bounded tool reply concealed changed full completion")
					}
				}
			}
			// Model/tool checkpoint was never written; restart the database client
			// and claim a new lease while the saved checkpoint still says in-flight.
			sqltest.ExpireDelegationLease(t, s, ctx, work.ID)
			s.Close()
			reopened, err := sqlite.Open(ctx, os.Getenv("SPROUT_TEST_DATABASE_PATH"), policies.New())
			sqltest.Require(t, err)
			defer reopened.Close()
			work, err = reopened.Claim(ctx, "reply-recovery", time.Minute)
			sqltest.Require(t, err)
			host := &recoveryHost{outcomes: map[hostport.Owner]execcontract.Result{owner: full.Result}, acks: map[hostport.Owner]bool{}}
			coordinator, err := processrun.Open(ctx, host, reopened)
			sqltest.Require(t, err)
			registry := toolspkg.New(reopened, nil, nil, nil, nil, nil)
			reply, found, err := registry.RecoverInterruptedEffect(ctx, work, call)
			sqltest.Require(t, err)
			if found != (mode != "missing-reply") {
				t.Fatalf("recovery found=%v mode=%s", found, mode)
			}
			if found {
				want, err := processrun.ModelExecReply(ctx, first.Result)
				sqltest.Require(t, err)
				if reply != want {
					t.Fatal("recovered tool wire changed")
				}
				result, err := coordinator.ExecModel(ctx, work, call)
				sqltest.Require(t, err)
				if result != reply {
					t.Fatal("direct replay changed original receipt")
				}
			}
			if host.starts != 0 {
				t.Fatal("recovery executed a command")
			}
			results, err := reopened.ProcessResults(ctx, work, 0)
			sqltest.Require(t, err)
			wantResults := 1
			if mode == "foreground" {
				wantResults = 0
			}
			if len(results) != wantResults {
				t.Fatalf("duplicate/lost runtime completion: %d", len(results))
			}
			if len(results) == 1 && results[0].Result.Stdout != strings.ReplaceAll(full.Result.Stdout, "\x00", "\uFFFD") {
				t.Fatal("full completion truncated by tool budget")
			}
			if mode == "missing-reply" && !errors.Is(reopened.CommitProcessReply(ctx, full), recorderr.ErrConflict) {
				t.Fatal("invented a second terminal tool reply after delivery")
			}
		})
	}
}

func TestProcessToolReplyRejectsChangedAdmission(t *testing.T) {
	for _, mode := range []string{"args", "legacy", "lease", "cancel", "archive", "foreign-session"} {
		t.Run(mode, func(t *testing.T) {
			s, ctx := sqltest.Database(t)
			session, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "isolated receipt"})
			sqltest.Require(t, err)
			work, owner, call := admittedProcessFixture(t, s, session.ID)
			c := completionFor(owner)
			c.Result.Status = "running"
			c.Result.ExitCode = nil
			sqltest.Require(t, s.CommitProcessReply(ctx, c))
			switch mode {
			case "args":
				call.Arguments = `{"command":"changed"}`
				wire, _ := json.Marshal(processCheckpoint(call))
				sqltest.Require(t, sqltest.CommitFixture(s, ctx, work, wire))
			case "legacy":
				_, err = s.Pool.ExecContext(ctx, "UPDATE process_receipts SET call_sha256=NULL WHERE action_id=?1", owner.ActionID)
				sqltest.Require(t, err)
			case "lease":
				work.Generation++
			case "cancel":
				sqltest.Require(t, s.CancelWork(ctx, work.ID))
			case "archive":
				_, err = s.Pool.ExecContext(ctx, "UPDATE sessions SET archived_at=(strftime('%Y-%m-%d %H:%M:%f', 'now') || '000000+00:00') WHERE session_id=?1", session.ID)
				sqltest.Require(t, err)
			case "foreign-session":
				work.SessionID = recorderr.NewID()
			}
			_, found, _ := s.ProcessToolReply(ctx, work, call)
			if found {
				t.Fatal("foreign/stale call recovered private reply")
			}
			launched := false
			err = s.StartProcess(ctx, work, owner, call, func(context.Context) error { launched = true; return nil })
			if err == nil || launched {
				t.Fatal("changed/legacy identity launched")
			}
		})
	}
}

func TestProcessToolReplyCommitAtomicAndDelete(t *testing.T) {
	s, ctx := sqltest.Database(t)
	_, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "primary"})
	sqltest.Require(t, err)
	session, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "private", Kind: chatdata.SessionSideChat})
	sqltest.Require(t, err)
	work, owner, call := admittedProcessFixture(t, s, session.ID)
	c := completionFor(owner)
	// A deferred trigger fails at transaction commit, after both updates ran.
	_, err = s.Pool.ExecContext(ctx, `CREATE TABLE reject_reply_fixture_parent(id INTEGER PRIMARY KEY); CREATE TABLE reject_reply_fixture_violation(id INTEGER REFERENCES reject_reply_fixture_parent(id) DEFERRABLE INITIALLY DEFERRED); CREATE TRIGGER reject_reply_fixture AFTER UPDATE ON process_receipts WHEN NEW.tool_reply_json IS NOT NULL BEGIN INSERT INTO reject_reply_fixture_violation VALUES(1); END`)
	sqltest.Require(t, err)
	if s.CommitProcessReply(ctx, c) == nil {
		t.Fatal("expected commit failure")
	}
	var pending bool
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, "SELECT status='pending' AND completion_json IS NULL AND tool_reply_json IS NULL FROM process_receipts WHERE action_id=?1", owner.ActionID).Scan(&pending))
	if !pending {
		t.Fatal("partial reply/inline settlement survived rollback")
	}
	_, found, err := s.ProcessToolReply(ctx, work, call)
	sqltest.Require(t, err)
	if found {
		t.Fatal("failed commit became recoverable")
	}
	_, err = s.Pool.ExecContext(ctx, "DROP TRIGGER reject_reply_fixture")
	sqltest.Require(t, err)
	sqltest.Require(t, s.CommitProcessReply(ctx, c))
	changed := c
	changed.Result.Stdout += "changed"
	if !errors.Is(s.CommitProcessReply(ctx, changed), recorderr.ErrConflict) {
		t.Fatal("receipt changed after return")
	}
	sqltest.Require(t, s.CancelWork(ctx, work.ID))
	sqltest.Require(t, s.DeleteSession(ctx, session.ID))
	sqltest.Require(t, s.ReceiveProcessCompletion(ctx, c))
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, "SELECT tool_reply_json IS NULL AND completion_json IS NULL AND work_id IS NULL FROM process_receipts WHERE action_id=?1", owner.ActionID).Scan(&pending))
	if !pending {
		t.Fatal("deleted session retained private reply")
	}
}
