package process_test

import (
	"errors"
	"strings"
	"testing"

	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	execcontract "github.com/dearsprout/sprout/internal/capabilities/sandbox/exec"
	hostport "github.com/dearsprout/sprout/internal/capabilities/sandbox/host"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	processrun "github.com/dearsprout/sprout/internal/features/process"
)

func TestWireIndependentNULMetadata(t *testing.T) {
	for _, model := range []bool{false, true} {
		t.Run(map[bool]string{false: "typed-entry", true: "model-entry"}[model], func(t *testing.T) {
			s, ctx := sqltest.Database(t)
			sess, e := s.CreateSession(ctx, chatdata.SessionInput{Title: "wire nul"})
			sqltest.Require(t, e)
			w, o, call := admittedProcessFixture(t, s, sess.ID)
			c := completionFor(o)
			c.Result.Stdout = "before\x00after"
			tail := c.Result.Stdout
			count := 12
			c.Result.OutputTail = &tail
			c.Result.OutputChars = &count
			if model {
				e = s.CommitProcessModelReply(ctx, c)
			} else {
				e = s.CommitProcessReply(ctx, c)
			}
			sqltest.Require(t, e)
			raw, found, e := s.ProcessModelReply(ctx, w, call)
			sqltest.Require(t, e)
			if !found || strings.Contains(raw, `\u0000`) {
				t.Fatal("NUL did not normalize", raw)
			}
			sqltest.Require(t, s.ReceiveProcessCompletion(ctx, c))
		})
	}
}

func TestWireIndependentAtomicProjection(t *testing.T) {
	s, ctx := sqltest.Database(t)
	sess, e := s.CreateSession(ctx, chatdata.SessionInput{Title: "wire atomic"})
	sqltest.Require(t, e)
	w, o, call := admittedProcessFixture(t, s, sess.ID)
	c := completionFor(o)
	_, e = s.Pool.ExecContext(ctx, `CREATE TABLE reject_wire_parent(id INTEGER PRIMARY KEY); CREATE TABLE reject_wire_violation(id INTEGER REFERENCES reject_wire_parent(id) DEFERRABLE INITIALLY DEFERRED); CREATE TRIGGER reject_wire AFTER UPDATE ON process_receipts WHEN NEW.model_reply_json IS NOT NULL BEGIN INSERT INTO reject_wire_violation VALUES(1); END`)
	sqltest.Require(t, e)
	if e = s.CommitProcessModelReply(ctx, c); e == nil {
		t.Fatal("expected deferred failure")
	}
	var clean bool
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT status='pending' AND completion_json IS NULL AND completion_sha256 IS NULL AND tool_reply_json IS NULL AND model_reply_json IS NULL AND model_reply_version IS NULL FROM process_receipts WHERE action_id=?1`, o.ActionID).Scan(&clean))
	if !clean {
		t.Fatal("partial receipt committed")
	}
	if _, found, e := s.ProcessModelReply(ctx, w, call); e != nil || found {
		t.Fatal("failed transaction replayed", found, e)
	}
	_, e = s.Pool.ExecContext(ctx, `DROP TRIGGER reject_wire`)
	sqltest.Require(t, e)
	sqltest.Require(t, s.CommitProcessModelReply(ctx, c))
	raw, found, e := s.ProcessModelReply(ctx, w, call)
	sqltest.Require(t, e)
	if !found || !strings.Contains(raw, `"stdout":"synthetic stdout"`) {
		t.Fatal(raw)
	}
	sqltest.Require(t, s.ReceiveProcessCompletion(ctx, c))
	var disposition string
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT status FROM process_receipts WHERE action_id=?1`, o.ActionID).Scan(&disposition))
	if disposition != "inline" {
		t.Fatal(disposition)
	}
}

func TestWireIndependentCorruptionIdentity(t *testing.T) {
	for _, mode := range []string{"model", "internal", "agent", "session", "callhash", "version"} {
		t.Run(mode, func(t *testing.T) {
			s, ctx := sqltest.Database(t)
			sess, e := s.CreateSession(ctx, chatdata.SessionInput{Title: "wire corrupt"})
			sqltest.Require(t, e)
			w, o, call := admittedProcessFixture(t, s, sess.ID)
			sqltest.Require(t, s.CommitProcessModelReply(ctx, completionFor(o)))
			q := map[string]string{"model": `UPDATE process_receipts SET model_reply_json='{}' WHERE action_id=?1`, "internal": `UPDATE process_receipts SET tool_reply_json=tool_reply_json||' ' WHERE action_id=?1`, "agent": `UPDATE process_receipts SET agent_id='foreign-agent' WHERE action_id=?1`, "session": `UPDATE process_receipts SET session_id='foreign-session' WHERE action_id=?1`, "callhash": `UPDATE process_receipts SET call_sha256='ffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff' WHERE action_id=?1`, "version": `UPDATE process_receipts SET model_reply_version=2 WHERE action_id=?1`}[mode]
			_, e = s.Pool.ExecContext(ctx, q, o.ActionID)
			if mode == "version" {
				if e == nil {
					t.Fatal("unsupported version admitted")
				}
				return
			}
			sqltest.Require(t, e)
			_, found, e := s.ProcessModelReply(ctx, w, call)
			if found || (e == nil && (mode == "internal" || mode == "model")) {
				t.Fatal("invalid receipt returned", found, e)
			}
		})
	}
}

func TestWireIndependentDeletionClearsProjection(t *testing.T) {
	s, ctx := sqltest.Database(t)
	_, e := s.CreateSession(ctx, chatdata.SessionInput{Title: "primary"})
	sqltest.Require(t, e)
	sess, e := s.CreateSession(ctx, chatdata.SessionInput{Title: "wire delete", Kind: chatdata.SessionSideChat})
	sqltest.Require(t, e)
	w, o, _ := admittedProcessFixture(t, s, sess.ID)
	c := completionFor(o)
	sqltest.Require(t, s.CommitProcessModelReply(ctx, c))
	sqltest.Require(t, s.CancelWork(ctx, w.ID))
	sqltest.Require(t, s.DeleteSession(ctx, sess.ID))
	var cleared bool
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT work_id IS NULL AND completion_json IS NULL AND tool_reply_json IS NULL AND model_reply_json IS NULL AND model_reply_version IS NULL FROM process_receipts WHERE action_id=?1`, o.ActionID).Scan(&cleared))
	if !cleared {
		t.Fatal("deleted plaintext retained")
	}
	sqltest.Require(t, s.ReceiveProcessCompletion(ctx, c))
}

func TestWireIndependentTruncatedReceiptRequiresMetadata(t *testing.T) {
	s, ctx := sqltest.Database(t)
	sess, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "truncated current receipt"})
	sqltest.Require(t, err)
	w, o, call := admittedProcessFixture(t, s, sess.ID)
	completion := completionFor(o)
	completion.Result.Stdout = strings.Repeat("old", 20000)
	if err := s.CommitProcessReply(ctx, completion); !errors.Is(err, execcontract.ErrInvalid) {
		t.Fatalf("missing merged tail accepted: %v", err)
	}
	if raw, found, err := s.ProcessModelReply(ctx, w, call); err != nil || found || raw != "" {
		t.Fatalf("rejected receipt became model output: %q %t %v", raw, found, err)
	}
	tail, chars := "actual host merged tail", 60000
	completion.Result.OutputTail, completion.Result.OutputChars = &tail, &chars
	sqltest.Require(t, s.CommitProcessReply(ctx, completion))
	want, err := processrun.ModelExecReply(ctx, completion.Result)
	sqltest.Require(t, err)
	raw, found, err := s.ProcessModelReply(ctx, w, call)
	sqltest.Require(t, err)
	if !found || raw != want {
		t.Fatalf("current model projection changed: %s", raw)
	}
	h := &recoveryHost{outcomes: map[hostport.Owner]execcontract.Result{o: completion.Result}, acks: map[hostport.Owner]bool{}}
	coordinator, err := processrun.Open(ctx, h, s)
	sqltest.Require(t, err)
	raw, err = coordinator.ExecModel(ctx, w, call)
	sqltest.Require(t, err)
	if raw != want || h.starts != 0 {
		t.Fatal("committed receipt was reformatted or execution replayed")
	}
	sqltest.Require(t, s.CommitProcessModelReply(ctx, completion))
}
