package process_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	sqlite "github.com/dearsprout/sprout/internal/adapters/sqlite"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	execcontract "github.com/dearsprout/sprout/internal/capabilities/sandbox/exec"
	hostport "github.com/dearsprout/sprout/internal/capabilities/sandbox/host"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	processrun "github.com/dearsprout/sprout/internal/features/process"
	processdata "github.com/dearsprout/sprout/internal/features/process/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

// Independent synthetic host: exercises coordinator/store boundaries, not OS exec.
type controlRuntimeIndependentHost struct {
	*independentStopHost
	writes, polls, clears, reads atomic.Int32
	entered, release             chan struct{}
	receipt                      bool
}

func (h *controlRuntimeIndependentHost) Log(o hostport.Owner, id string, offset, limit int) (hostport.Log, error) {
	return hostport.Log{}, nil
}

func (h *controlRuntimeIndependentHost) Snapshots(hostport.Owner) []hostport.Snapshot {
	return []hostport.Snapshot{}
}

func (h *controlRuntimeIndependentHost) PollAction(ctx context.Context, o hostport.Owner, id, action string, d time.Duration) (execcontract.Result, error) {
	h.polls.Add(1)
	if h.entered != nil {
		close(h.entered)
		select {
		case <-h.release:
		case <-ctx.Done():
			return execcontract.Result{}, ctx.Err()
		}
	}
	return controlRuntimeIndependentResult(id), nil
}

func controlRuntimeIndependentResult(id string) execcontract.Result {
	tail := "synthetic"
	n := 9
	return execcontract.Result{SessionID: id, Status: "running", Stdout: tail, OutputTail: &tail, OutputChars: &n}
}

func (h *controlRuntimeIndependentHost) PollReceipt(o hostport.Owner, id, action string, d time.Duration) (execcontract.Result, bool, error) {
	h.reads.Add(1)
	return controlRuntimeIndependentResult(id), h.receipt, nil
}

func (h *controlRuntimeIndependentHost) Write(ctx context.Context, o hostport.Owner, id, action, data string, eof bool) (hostport.InputResult, error) {
	h.writes.Add(1)
	return hostport.InputResult{SessionID: id, BytesWritten: len(data), StdinClosed: eof}, nil
}

func (h *controlRuntimeIndependentHost) SendKeys(ctx context.Context, o hostport.Owner, id, action string, keys []string, eof bool) (hostport.InputResult, error) {
	b, _ := hostport.EncodeKeys(keys)
	return h.Write(ctx, o, id, action, string(b), eof)
}

func (h *controlRuntimeIndependentHost) InputReceipt(o hostport.Owner, id, action, data string, eof bool) (hostport.InputResult, bool, error) {
	h.reads.Add(1)
	return hostport.InputResult{SessionID: id, BytesWritten: len(data), StdinClosed: eof}, h.receipt, nil
}

func (h *controlRuntimeIndependentHost) Clear(hostport.Owner, string) error {
	h.clears.Add(1)
	return nil
}

func controlRuntimeIndependentFixture(t *testing.T, s *sqlite.Store, name string) (workdata.Work, hostport.Owner, rttool.Call, *controlRuntimeIndependentHost, *processrun.Coordinator) {
	t.Helper()
	ctx := t.Context()
	_, e := s.CreateSession(ctx, chatdata.SessionInput{Title: "control independent primary"})
	sqltest.Require(t, e)
	sess, e := s.CreateSession(ctx, chatdata.SessionInput{Title: "control independent", Kind: chatdata.SessionSideChat})
	sqltest.Require(t, e)
	w, o, _ := admittedProcessFixture(t, s, sess.ID)
	args := fmt.Sprintf(`{"session_id":%q}`, hostport.ProcessID(o))
	if name == "process.list" {
		args = `{}`
	} else if name == "process.write" {
		args = fmt.Sprintf(`{"session_id":%q,"data":"one"}`, hostport.ProcessID(o))
	} else if name == "process.send_keys" {
		args = fmt.Sprintf(`{"session_id":%q,"keys":["enter"]}`, hostport.ProcessID(o))
	}
	call := rttool.Call{ToolCall: llm.ToolCall{Arguments: args, ID: recorderr.NewID(), Name: name}, Step: 2}
	raw, _ := json.Marshal(processCheckpoint(call))
	sqltest.Require(t, sqltest.CommitFixture(s, ctx, w, raw))
	h := &controlRuntimeIndependentHost{independentStopHost: newIndependentStopHost(), receipt: true}
	h.seed(o, "running")
	co, e := processrun.Open(ctx, h, s)
	sqltest.Require(t, e)
	return w, o, call, h, co
}

func TestControlRuntimeIndependentFullIdentityAndFences(t *testing.T) {
	for _, mode := range []string{"args", "name", "round", "id", "session", "generation", "lease-owner", "expired", "checkpoint", "agent", "target", "revoke", "cancel", "new-input", "archive"} {
		t.Run(mode, func(t *testing.T) {
			s, ctx := sqltest.Database(t)
			w, o, call, h, co := controlRuntimeIndependentFixture(t, s, "process.write")
			switch mode {
			case "args":
				call.Arguments = call.Arguments + " "
			case "name":
				call.Name = "process.poll"
			case "round":
				call.Step++
			case "id":
				call.ID = "other"
			case "session":
				w.SessionID = "foreign"
			case "generation":
				w.Generation++
			case "lease-owner":
				w.Owner = "other"
			case "expired":
				_, e := s.Pool.ExecContext(ctx, `UPDATE work_executions SET lease_expires_at=(strftime('%Y-%m-%d %H:%M:%f', 'now', '-1 second') || '000000+00:00') WHERE work_id=?1`, w.ID)
				sqltest.Require(t, e)
			case "checkpoint":
				_, e := s.Pool.ExecContext(ctx, `UPDATE work_executions SET checkpoint_json='{}' WHERE work_id=?1`, w.ID)
				sqltest.Require(t, e)
			case "agent":
				_, e := s.Pool.ExecContext(ctx, `UPDATE process_receipts SET agent_id='foreign' WHERE action_id=?1`, o.ActionID)
				sqltest.Require(t, e)
			case "target":
				_, e := s.Pool.ExecContext(ctx, `UPDATE process_receipts SET process_id='aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa' WHERE action_id=?1`, o.ActionID)
				sqltest.Require(t, e)
			case "revoke":
				sqltest.Require(t, s.RevokeProcess(ctx, o))
			case "cancel":
				sqltest.Require(t, s.CancelWork(ctx, w.ID))
			case "new-input":
				_, e := s.SubmitWorkInput(ctx, w.SessionID, w.ID, recorderr.NewID(), "stop")
				sqltest.Require(t, e)
			case "archive":
				_, e := s.Pool.ExecContext(ctx, `UPDATE sessions SET archived_at=(strftime('%Y-%m-%d %H:%M:%f', 'now') || '000000+00:00') WHERE session_id=?1`, w.SessionID)
				sqltest.Require(t, e)
			}
			_, e := co.ControlModel(ctx, w, call)
			if e == nil || h.writes.Load() != 0 {
				t.Fatalf("unsafe dispatch: err=%v writes=%d", e, h.writes.Load())
			}
		})
	}
}

func TestControlRuntimeIndependentCommitFailureNeverRepeats(t *testing.T) {
	for _, name := range []string{"process.write", "process.send_keys", "process.poll", "process.kill", "process.clear"} {
		for _, receipt := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/receipt=%v", name, receipt), func(t *testing.T) {
				s, ctx := sqltest.Database(t)
				w, _, call, h, co := controlRuntimeIndependentFixture(t, s, name)
				h.receipt = receipt
				_, e := s.Pool.ExecContext(ctx, `CREATE TABLE reject_control_independent_parent(id INTEGER PRIMARY KEY); CREATE TABLE reject_control_independent_violation(id INTEGER REFERENCES reject_control_independent_parent(id) DEFERRABLE INITIALLY DEFERRED); CREATE TRIGGER reject_control_independent AFTER UPDATE ON process_controls WHEN NEW.reply_json IS NOT NULL BEGIN INSERT INTO reject_control_independent_violation VALUES(1); END`)
				sqltest.Require(t, e)
				if _, e = co.ControlModel(ctx, w, call); e == nil {
					t.Fatal("commit failure not injected")
				}
				var pending bool
				sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT reply_json IS NULL AND reply_sha256 IS NULL AND completed_at IS NULL FROM process_controls WHERE work_id=?1`, w.ID).Scan(&pending))
				if !pending {
					t.Fatal("partial commit")
				}
				_, e = s.Pool.ExecContext(ctx, `DROP TRIGGER reject_control_independent`)
				sqltest.Require(t, e)
				_, e = co.ControlModel(ctx, w, call)
				if name == "process.kill" || name == "process.clear" || !receipt {
					if !errors.Is(e, execcontract.ErrOutcomeUnknown) {
						t.Fatalf("uncertain result falsely resolved: %v", e)
					}
				} else {
					sqltest.Require(t, e)
				}
				if h.writes.Load() > 1 || h.polls.Load() > 1 || h.kills > 1 || h.clears.Load() > 1 {
					t.Fatal("repeated host effect")
				}
			})
		}
	}
}

func TestControlRuntimeIndependentPollDoesNotBlockCancellation(t *testing.T) {
	s, ctx := sqltest.Database(t)
	w, _, call, h, co := controlRuntimeIndependentFixture(t, s, "process.poll")
	h.entered = make(chan struct{})
	h.release = make(chan struct{})
	done := make(chan error, 1)
	go func() { _, e := co.ControlModel(ctx, w, call); done <- e }()
	<-h.entered
	short, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
	defer cancel()
	sqltest.Require(t, s.CancelWork(short, w.ID))
	close(h.release)
	if e := <-done; e == nil {
		t.Fatal("cancelled poll committed")
	}
	var n int
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT count(*) FROM process_controls WHERE work_id=?1 AND reply_json IS NOT NULL`, w.ID).Scan(&n))
	if n != 0 {
		t.Fatal("cancelled reply persisted")
	}
}

func TestControlRuntimeIndependentRecheckAfterPrepare(t *testing.T) {
	for _, mode := range []string{"cancel", "revoke", "input", "result", "checkpoint", "lease"} {
		t.Run(mode, func(t *testing.T) {
			s, ctx := sqltest.Database(t)
			w, o, call, _, _ := controlRuntimeIndependentFixture(t, s, "process.write")
			_, e := s.PrepareProcessControl(ctx, w, call)
			sqltest.Require(t, e)
			switch mode {
			case "cancel":
				sqltest.Require(t, s.CancelWork(ctx, w.ID))
			case "revoke":
				sqltest.Require(t, s.RevokeProcess(ctx, o))
			case "input":
				_, e = s.SubmitWorkInput(ctx, w.SessionID, w.ID, recorderr.NewID(), "new")
				sqltest.Require(t, e)
			case "result":
				sqltest.Require(t, s.ReceiveProcessCompletion(ctx, completionFor(o)))
			case "checkpoint":
				_, e = s.Pool.ExecContext(ctx, `UPDATE work_executions SET checkpoint_json='{}' WHERE work_id=?1`, w.ID)
				sqltest.Require(t, e)
			case "lease":
				_, e = s.Pool.ExecContext(ctx, `UPDATE work_executions SET lease_expires_at=(strftime('%Y-%m-%d %H:%M:%f', 'now', '-1 second') || '000000+00:00') WHERE work_id=?1`, w.ID)
				sqltest.Require(t, e)
			}
			invoked := false
			_, e = s.DispatchProcessControl(ctx, w, call, func(context.Context, processdata.ControlTicket) (string, error) { invoked = true; return `{}`, nil })
			if e == nil || invoked {
				t.Fatalf("stale prepared intent dispatched: %v %v", e, invoked)
			}
		})
	}
}

func TestControlRuntimeIndependentExactReplayCorruptionDeletion(t *testing.T) {
	for _, mode := range []string{"exact", "revoke-history", "hash", "callhash", "session", "agent", "delete"} {
		t.Run(mode, func(t *testing.T) {
			s, ctx := sqltest.Database(t)
			w, o, call, h, co := controlRuntimeIndependentFixture(t, s, "process.write")
			raw, e := co.ControlModel(ctx, w, call)
			sqltest.Require(t, e)
			switch mode {
			case "revoke-history":
				sqltest.Require(t, s.RevokeProcess(ctx, o))
			case "hash":
				_, e = s.Pool.ExecContext(ctx, `UPDATE process_controls SET reply_json='{}' WHERE work_id=?1`, w.ID)
			case "callhash":
				_, e = s.Pool.ExecContext(ctx, `UPDATE process_controls SET call_sha256='ffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff' WHERE work_id=?1`, w.ID)
			case "session":
				_, e = s.Pool.ExecContext(ctx, `UPDATE process_controls SET session_id='foreign' WHERE work_id=?1`, w.ID)
			case "agent":
				_, e = s.Pool.ExecContext(ctx, `UPDATE process_controls SET agent_id='foreign' WHERE work_id=?1`, w.ID)
			case "delete":
				sqltest.Require(t, s.CancelWork(ctx, w.ID))
				e = s.DeleteSession(ctx, w.SessionID)
			}
			sqltest.Require(t, e)
			got, found, e := s.ProcessControlReply(ctx, w, call)
			if mode == "exact" || mode == "revoke-history" {
				sqltest.Require(t, e)
				if !found || got != raw {
					t.Fatal("reply changed")
				}
				again, e := co.ControlModel(ctx, w, call)
				sqltest.Require(t, e)
				if again != raw || h.writes.Load() != 1 {
					t.Fatal("replay changed or repeated")
				}
			} else if found {
				t.Fatal("corruption/deletion recovered")
			}
			if mode == "delete" {
				var n int
				sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT count(*) FROM process_controls WHERE work_id=?1`, w.ID).Scan(&n))
				if n != 0 {
					t.Fatal("deleted text retained")
				}
			}
		})
	}
}
