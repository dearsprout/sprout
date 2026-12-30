package process_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"sync"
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
	processdata "github.com/dearsprout/sprout/internal/features/process/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/job"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

// Exercise the real SQLite/runtime coordinator with a controlled host. Real
// Linux process behavior is covered separately, not claimed by these tests.
type controlHost struct {
	*independentStopHost
	controlMu                sync.Mutex
	counts                   map[string]int
	inputs                   map[string]hostport.InputResult
	polls                    map[string]execcontract.Result
	pollEntered, pollRelease chan struct{}
}

func newControlHost() *controlHost {
	return &controlHost{independentStopHost: newIndependentStopHost(), counts: map[string]int{}, inputs: map[string]hostport.InputResult{}, polls: map[string]execcontract.Result{}}
}

func (h *controlHost) Log(o hostport.Owner, id string, offset, limit int) (hostport.Log, error) {
	h.controlMu.Lock()
	defer h.controlMu.Unlock()
	h.counts["log"]++
	return hostport.Log{Result: execcontract.Result{SessionID: id, Status: "running"}, Offset: offset, Limit: limit, Lines: []string{"observed"}, Tail: "observed"}, nil
}

func (h *controlHost) Snapshots(o hostport.Owner) []hostport.Snapshot {
	h.controlMu.Lock()
	defer h.controlMu.Unlock()
	h.counts["list"]++
	return []hostport.Snapshot{{ID: "visible", Status: "running"}}
}

func (h *controlHost) PollAction(ctx context.Context, o hostport.Owner, id, action string, d time.Duration) (execcontract.Result, error) {
	if h.pollEntered != nil {
		close(h.pollEntered)
		select {
		case <-h.pollRelease:
		case <-ctx.Done():
			return execcontract.Result{}, ctx.Err()
		}
	}
	h.controlMu.Lock()
	defer h.controlMu.Unlock()
	h.counts["poll"]++
	tail, n := "delta", 5
	r := execcontract.Result{SessionID: id, Status: "running", Stdout: tail, OutputTail: &tail, OutputChars: &n}
	h.polls[action] = r
	return r, nil
}

func (h *controlHost) PollReceipt(o hostport.Owner, id, action string, d time.Duration) (execcontract.Result, bool, error) {
	h.controlMu.Lock()
	defer h.controlMu.Unlock()
	r, ok := h.polls[action]
	return r, ok, nil
}

func (h *controlHost) Write(ctx context.Context, o hostport.Owner, id, action, data string, eof bool) (hostport.InputResult, error) {
	h.controlMu.Lock()
	defer h.controlMu.Unlock()
	h.counts["write"]++
	r := hostport.InputResult{SessionID: id, BytesWritten: len(data), StdinClosed: eof}
	h.inputs[action] = r
	return r, nil
}

func (h *controlHost) SendKeys(ctx context.Context, o hostport.Owner, id, action string, keys []string, eof bool) (hostport.InputResult, error) {
	b, e := hostport.EncodeKeys(keys)
	if e != nil {
		return hostport.InputResult{}, e
	}
	return h.Write(ctx, o, id, action, string(b), eof)
}

func (h *controlHost) InputReceipt(o hostport.Owner, id, action, data string, eof bool) (hostport.InputResult, bool, error) {
	h.controlMu.Lock()
	defer h.controlMu.Unlock()
	r, ok := h.inputs[action]
	return r, ok, nil
}

func (h *controlHost) Clear(o hostport.Owner, id string) error {
	h.controlMu.Lock()
	defer h.controlMu.Unlock()
	h.counts["clear"]++
	return nil
}

func controlFixture(t *testing.T, s *sqlite.Store, name string) (workdata.Work, hostport.Owner, rttool.Call) {
	t.Helper()
	session, e := s.CreateSession(t.Context(), chatdata.SessionInput{Title: "control", Kind: chatdata.SessionSideChat})
	sqltest.Require(t, e)
	w, o, _ := admittedProcessFixture(t, s, session.ID)
	args := map[string]any{}
	if name != "process.list" {
		args["session_id"] = hostport.ProcessID(o)
	}
	if name == "process.write" {
		args["data"] = "literal\n"
		args["eof"] = true
	}
	if name == "process.send_keys" {
		args["keys"] = []string{"enter"}
	}
	if name == "process.poll" {
		args["timeout"] = 0
	}
	raw, _ := json.Marshal(args)
	call := rttool.Call{ToolCall: llm.ToolCall{Arguments: string(raw), ID: recorderr.NewID(), Name: name}, Step: 2}
	wire, _ := json.Marshal(processCheckpoint(call))
	sqltest.Require(t, sqltest.CommitFixture(s, t.Context(), w, wire))
	return w, o, call
}

func TestProcessControlAllRepliesAndRecovery(t *testing.T) {
	for _, name := range []string{"process.list", "process.read_log", "process.poll", "process.write", "process.send_keys", "process.kill", "process.clear"} {
		t.Run(name, func(t *testing.T) {
			s, ctx := sqltest.Database(t)
			h := newControlHost()
			c, e := processrun.Open(ctx, h, s)
			sqltest.Require(t, e)
			w, o, call := controlFixture(t, s, name)
			h.seed(o, "running")
			first, e := c.ControlModel(ctx, w, call)
			sqltest.Require(t, e)
			var wg sync.WaitGroup
			for range 8 {
				wg.Add(1)
				go func() {
					defer wg.Done()
					r, e := c.ControlModel(ctx, w, call)
					if e != nil || r != first {
						t.Errorf("retry changed %s %v", r, e)
					}
				}()
			}
			wg.Wait()
			count := 0
			for _, n := range h.counts {
				count += n
			}
			count += h.kills
			if count != 1 {
				t.Fatal("repeated host dispatch", count)
			}
			sqltest.ExpireDelegationLease(t, s, ctx, w.ID)
			s.Close()
			reopened, e := sqlite.Open(ctx, os.Getenv("SPROUT_TEST_DATABASE_PATH"), policies.New())
			sqltest.Require(t, e)
			defer reopened.Close()
			w, e = reopened.Claim(ctx, "control-recovery", time.Minute)
			sqltest.Require(t, e)
			registry := toolspkg.New(reopened, nil, nil, nil, nil, nil)
			got, found, e := registry.RecoverInterruptedEffect(ctx, w, call)
			sqltest.Require(t, e)
			if !found || got != first {
				t.Fatal("runtime recovery changed", got)
			}
			changed := call
			changed.Arguments = `{"session_id":"foreign"}`
			if _, _, e = reopened.ProcessControlReply(ctx, w, changed); e == nil {
				t.Fatal("changed call accepted")
			}
		})
	}
}

func TestProcessControlIntentDoesNotReplayMutation(t *testing.T) {
	for _, name := range []string{"process.poll", "process.write", "process.send_keys", "process.kill", "process.clear"} {
		for _, observed := range []bool{false, true} {
			t.Run(name+map[bool]string{false: "/missing", true: "/observed"}[observed], func(t *testing.T) {
				s, ctx := sqltest.Database(t)
				h := newControlHost()
				c, e := processrun.Open(ctx, h, s)
				sqltest.Require(t, e)
				w, o, call := controlFixture(t, s, name)
				h.seed(o, "running")
				ticket, e := s.PrepareProcessControl(ctx, w, call)
				sqltest.Require(t, e)
				if observed {
					switch name {
					case "process.poll":
						_, e = h.PollAction(ctx, o, hostport.ProcessID(o), ticket.ActionID, 0)
					case "process.write", "process.send_keys":
						req, _ := processdata.DecodeControl(call)
						data := req.Data
						if name == "process.send_keys" {
							b, _ := hostport.EncodeKeys(req.Keys)
							data = string(b)
						}
						_, e = h.Write(ctx, o, hostport.ProcessID(o), ticket.ActionID, data, req.EOF)
					}
					sqltest.Require(t, e)
				}
				reply, e := c.ControlModel(ctx, w, call)
				recoverable := observed && (name == "process.poll" || name == "process.write" || name == "process.send_keys")
				if recoverable {
					sqltest.Require(t, e)
					if reply == "" {
						t.Fatal("lost observation")
					}
				} else if !errors.Is(e, execcontract.ErrOutcomeUnknown) {
					t.Fatal("uncertain effect replayed", reply, e)
				}
				count := 0
				for _, n := range h.counts {
					count += n
				}
				count += h.kills
				want := 0
				if recoverable {
					want = 1
				}
				if count != want {
					t.Fatal("new side effect during recovery", count, want)
				}
			})
		}
	}
}

func TestProcessControlPollDoesNotHoldWriter(t *testing.T) {
	s, ctx := sqltest.Database(t)
	h := newControlHost()
	c, e := processrun.Open(ctx, h, s)
	sqltest.Require(t, e)
	w, o, call := controlFixture(t, s, "process.poll")
	h.seed(o, "running")
	h.pollEntered = make(chan struct{})
	h.pollRelease = make(chan struct{})
	done := make(chan error, 1)
	go func() { _, e := c.ControlModel(ctx, w, call); done <- e }()
	<-h.pollEntered
	cancelCtx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	sqltest.Require(t, s.CancelWork(cancelCtx, w.ID))
	close(h.pollRelease)
	if e = <-done; !errors.Is(e, job.ErrLease) {
		t.Fatal("cancelled work received poll result", e)
	}
	var n int
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, "SELECT count(*) FROM process_controls WHERE reply_json IS NOT NULL").Scan(&n))
	if n != 0 {
		t.Fatal("late result committed")
	}
}

func TestProcessControlFenceAndDeletedPayload(t *testing.T) {
	for _, mode := range []string{"cancel", "revoke", "input", "foreign", "corrupt", "delete"} {
		t.Run(mode, func(t *testing.T) {
			s, ctx := sqltest.Database(t)
			h := newControlHost()
			c, e := processrun.Open(ctx, h, s)
			sqltest.Require(t, e)
			w, o, call := controlFixture(t, s, "process.write")
			h.seed(o, "running")
			if mode == "corrupt" || mode == "delete" {
				_, e = c.ControlModel(ctx, w, call)
				sqltest.Require(t, e)
			}
			switch mode {
			case "cancel":
				sqltest.Require(t, s.CancelWork(ctx, w.ID))
			case "revoke":
				sqltest.Require(t, s.RevokeProcess(ctx, o))
			case "input":
				_, e = s.SubmitWorkInput(ctx, w.SessionID, w.ID, recorderr.NewID(), "stop")
				sqltest.Require(t, e)
			case "foreign":
				_, e = s.Pool.ExecContext(ctx, "UPDATE process_receipts SET agent_id='foreign' WHERE action_id=?1", o.ActionID)
				sqltest.Require(t, e)
			case "corrupt":
				_, e = s.Pool.ExecContext(ctx, `UPDATE process_controls SET reply_json='{"forged":true}'`)
				sqltest.Require(t, e)
			case "delete":
				sqltest.Require(t, s.CancelWork(ctx, w.ID))
				sqltest.Require(t, s.DeleteSession(ctx, w.SessionID))
				var n int
				sqltest.Require(t, s.Pool.QueryRowContext(ctx, "SELECT count(*) FROM process_controls").Scan(&n))
				if n != 0 {
					t.Fatal("delete retained private reply")
				}
				return
			}
			if _, e = c.ControlModel(ctx, w, call); e == nil {
				t.Fatal("invalid control admitted")
			}
			want := 0
			if mode == "corrupt" {
				want = 1
			}
			if h.counts["write"] != want {
				t.Fatal("host reached", h.counts)
			}
		})
	}
}
