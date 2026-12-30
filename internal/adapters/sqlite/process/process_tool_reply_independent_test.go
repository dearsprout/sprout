package process_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	inference "github.com/dearsprout/sprout/internal/adapters/model"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	execcontract "github.com/dearsprout/sprout/internal/capabilities/sandbox/exec"
	hostport "github.com/dearsprout/sprout/internal/capabilities/sandbox/host"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	processrun "github.com/dearsprout/sprout/internal/features/process"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

type independentReplyHost struct {
	*independentStopHost
	failAck     bool
	ackAttempts int
}

func (h *independentReplyHost) Ack(o hostport.Owner, id string) error {
	h.ackAttempts++
	if h.failAck {
		return errors.New("independent lost ack")
	}
	return h.independentStopHost.Ack(o, id)
}

func TestIndependentToolReplyConcurrentWaitersAndAckLoss(t *testing.T) {
	for _, status := range []string{"running", "completed"} {
		t.Run(status, func(t *testing.T) {
			s, ctx := sqltest.Database(t)
			h := &independentReplyHost{independentStopHost: newIndependentStopHost(), failAck: true}
			c, e := processrun.Open(ctx, h, s)
			sqltest.Require(t, e)
			sess, e := s.CreateSession(ctx, chatdata.SessionInput{Title: "concurrent receipt"})
			sqltest.Require(t, e)
			w, o, call := admittedProcessFixture(t, s, sess.ID)
			full := execcontract.Result{SessionID: hostport.ProcessID(o), Status: status, Stdout: "\x00" + strings.Repeat("\x01", 40000) + "😀", Stderr: strings.Repeat("汉😀", 9000)}
			tail, chars := "真实宿主捕获的合并尾部", utf8.RuneCountInString(full.Stdout)+utf8.RuneCountInString(full.Stderr)
			full.OutputTail, full.OutputChars = &tail, &chars
			h.results[o] = full
			h.startEntered = make(chan struct{})
			h.startRelease = make(chan struct{})
			type answer struct {
				r execcontract.Result
				e error
			}
			answers := make(chan answer, 12)
			go func() { r, e := c.Exec(ctx, w, call); answers <- answer{r, e} }()
			<-h.startEntered
			var wg sync.WaitGroup
			for i := 0; i < 10; i++ {
				wg.Add(1)
				go func() { defer wg.Done(); r, e := c.Exec(ctx, w, call); answers <- answer{r, e} }()
			}
			short, cancel := context.WithTimeout(ctx, 25*time.Millisecond)
			_, e = c.Exec(short, w, call)
			cancel()
			if !errors.Is(e, context.DeadlineExceeded) {
				t.Fatal("waiter ignored cancel", e)
			}
			close(h.startRelease)
			wg.Wait()
			want, _ := json.Marshal(processrun.ToolReply(full))
			for i := 0; i < 11; i++ {
				a := <-answers
				sqltest.Require(t, a.e)
				got, _ := json.Marshal(a.r)
				if string(got) != string(want) || len(got) > 512<<10 || !utf8.ValidString(a.r.Stdout) || !a.r.Truncated {
					t.Fatal("reply was not exact bounded snapshot")
				}
			}
			if h.starts != 1 {
				t.Fatal("retried host Start", h.starts)
			}
			wire, found, e := s.ProcessToolReply(ctx, w, call)
			sqltest.Require(t, e)
			if !found || wire != string(want) {
				t.Fatal("persisted wire differs")
			}
			if status == "completed" {
				if h.ackAttempts != 1 || h.acked[o] {
					t.Fatal("ack failure fixture invalid")
				}
				h.failAck = false
				sqltest.Require(t, h.Deliver(ctx, c))
				rows, e := s.ProcessResults(ctx, w, 0)
				sqltest.Require(t, e)
				if len(rows) != 0 || !h.acked[o] {
					t.Fatal("lost ack duplicated runtime result")
				}
			}
		})
	}
}

func TestIndependentToolReplyBackgroundSnapshotAndScope(t *testing.T) {
	s, ctx := sqltest.Database(t)
	sess, e := s.CreateSession(ctx, chatdata.SessionInput{Title: "scope"})
	sqltest.Require(t, e)
	w, o, call := admittedProcessFixture(t, s, sess.ID)
	first := completionFor(o)
	first.Result.Status = "running"
	first.Result.Stdout = "original partial"
	sqltest.Require(t, s.CommitProcessReply(ctx, first))
	want, found, e := s.ProcessToolReply(ctx, w, call)
	sqltest.Require(t, e)
	if !found {
		t.Fatal("missing reply")
	}
	complete := completionFor(o)
	complete.Result.Stdout = "late full completion"
	sqltest.Require(t, s.ReceiveProcessCompletion(ctx, complete))
	sqltest.Require(t, s.ReceiveProcessCompletion(ctx, complete))
	got, found, e := s.ProcessToolReply(ctx, w, call)
	sqltest.Require(t, e)
	if !found || got != want {
		t.Fatal("late completion overwrote original reply")
	}
	rows, e := s.ProcessResults(ctx, w, 0)
	sqltest.Require(t, e)
	if len(rows) != 1 || rows[0].Result.Stdout != complete.Result.Stdout {
		t.Fatal("runtime completion lost/duplicated")
	}
	sqltest.Require(t, s.RevokeProcess(ctx, o))
	got, found, e = s.ProcessToolReply(ctx, w, call)
	sqltest.Require(t, e)
	if !found || got != want {
		t.Fatal("historical reply incorrectly treated as execution grant")
	}
	for _, mode := range []string{"args", "round", "session", "generation"} {
		t.Run(mode, func(t *testing.T) {
			badW, badCall := w, call
			switch mode {
			case "args":
				badCall.Arguments = `{"command":"changed"}`
			case "round":
				badCall.Step++
			case "session":
				badW.SessionID = "foreign"
			case "generation":
				badW.Generation++
			}
			_, found, _ := s.ProcessToolReply(ctx, badW, badCall)
			if found {
				t.Fatal("wrong scope recovered reply")
			}
		})
	}
}

func TestIndependentToolReplyCorruptionRejected(t *testing.T) {
	for _, mode := range []string{"status", "foreign-process", "unknown-field", "spacing", "oversize", "nul", "missing-field"} {
		t.Run(mode, func(t *testing.T) {
			s, ctx := sqltest.Database(t)
			sess, e := s.CreateSession(ctx, chatdata.SessionInput{Title: "corrupt"})
			sqltest.Require(t, e)
			w, o, call := admittedProcessFixture(t, s, sess.ID)
			c := completionFor(o)
			sqltest.Require(t, s.CommitProcessReply(ctx, c))
			wire, _, e := s.ProcessToolReply(ctx, w, call)
			sqltest.Require(t, e)
			var fields map[string]any
			sqltest.Require(t, json.Unmarshal([]byte(wire), &fields))
			switch mode {
			case "status":
				fields["status"] = "invented"
			case "foreign-process":
				fields["sessionId"] = "foreign"
			case "unknown-field":
				fields["surprise"] = "bad"
			case "oversize":
				fields["stdout"] = strings.Repeat("a", 40000)
			case "nul":
				fields["stdout"] = "\x00"
			case "missing-field":
				delete(fields, "durationMs")
			}
			bad, _ := json.Marshal(fields)
			if mode == "spacing" {
				bad = []byte(" " + wire)
			}
			_, e = s.Pool.ExecContext(ctx, "UPDATE process_receipts SET tool_reply_json=?2 WHERE action_id=?1", o.ActionID, string(bad))
			if mode == "nul" {
				if e == nil {
					_, found, e := s.ProcessToolReply(ctx, w, call)
					if e == nil || found {
						t.Fatal("NUL accepted")
					}
				}
				return
			}
			sqltest.Require(t, e)
			_, found, e := s.ProcessToolReply(ctx, w, call)
			if !errors.Is(e, recorderr.ErrConflict) || found {
				t.Fatal("corrupt reply accepted", e)
			}
		})
	}
}

func TestIndependentToolReplyAgentInflightRecoveryHTTP(t *testing.T) {
	for _, mode := range []string{"foreground", "background", "missing"} {
		t.Run(mode, func(t *testing.T) {
			s, ctx := sqltest.Database(t)
			sess, e := s.CreateSession(ctx, chatdata.SessionInput{Title: "agent recovery"})
			sqltest.Require(t, e)
			w, o, call := admittedProcessFixture(t, s, sess.ID)
			first := completionFor(o)
			first.Result.Stdout = "ORIGINAL_TOOL_REPLY"
			if mode == "background" {
				first.Result.Status = "running"
				first.Result.ExitCode = nil
			}
			want := ""
			if mode != "missing" {
				sqltest.Require(t, s.CommitProcessReply(ctx, first))
				want, _, e = s.ProcessModelReply(ctx, w, call)
				sqltest.Require(t, e)
			}
			full := completionFor(o)
			full.Result.Stdout = "LATE_RUNTIME_COMPLETION"
			if mode != "foreground" {
				sqltest.Require(t, s.ReceiveProcessCompletion(ctx, full))
			}
			sqltest.ExpireDelegationLease(t, s, ctx, w.ID)
			var calls atomic.Int32
			provider := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
				calls.Add(1)
				var body map[string]any
				if e := sqltest.DecodeModelFixture(req.Body, &body); e != nil {
					t.Error(e)
					rw.WriteHeader(500)
					return
				}
				messages := body["messages"].([]any)
				tools, runtime := 0, 0
				for _, raw := range messages {
					m := raw.(map[string]any)
					text, _ := m["content"].(string)
					if m["role"] == "tool" && m["tool_call_id"] == call.ID {
						tools++
						if mode == "missing" {
							if !strings.Contains(text, "previous execution was interrupted") {
								t.Error("missing receipt invented success")
							}
						} else if text != want {
							t.Error("agent changed persisted tool bytes")
						}
					}
					if strings.Contains(text, "LATE_RUNTIME_COMPLETION") {
						runtime++
						if m["role"] != "user" || !strings.Contains(text, "Runtime notification") {
							t.Error("late result promoted")
						}
					}
				}
				if tools != 1 {
					t.Error("expected one recovered tool reply", tools)
				}
				expectedRuntime := 1
				if mode == "foreground" {
					expectedRuntime = 0
				}
				if runtime != expectedRuntime {
					t.Error("wrong runtime count", runtime)
				}
				rw.Header().Set("Content-Type", "application/json")
				fmt.Fprint(rw, `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"independent recovery done"}}]}`)
			}))
			defer provider.Close()
			runtime := sqltest.NewRuntime(s, inference.Config{Endpoint: provider.URL, Model: "independent-local"}, nil, nil, nil, nil)
			runCtx, cancel := context.WithCancel(ctx)
			done := make(chan struct{})
			go func() { defer close(done); _ = runtime.Run(runCtx) }()
			defer func() { cancel(); <-done }()
			deadline := time.Now().Add(8 * time.Second)
			for {
				current, e := s.WorkByID(ctx, sess.ID, w.ID)
				sqltest.Require(t, e)
				if current.State == "completed" {
					if current.Result != "independent recovery done" {
						t.Fatal(current.Result)
					}
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("runtime not completed state=%s calls=%d", current.State, calls.Load())
				}
				time.Sleep(10 * time.Millisecond)
			}
			cancel()
			<-done
			if calls.Load() != 1 {
				t.Fatal("recovery re-executed model", calls.Load())
			}
			saved, e := s.WorkByID(ctx, sess.ID, w.ID)
			sqltest.Require(t, e)
			if saved.Resume.Cursor.InFlight != nil {
				t.Fatal("tool remained in flight")
			}
		})
	}
}

func TestIndependentToolReplyTerminalTailIntegrity(t *testing.T) {
	for _, field := range []string{"stdout", "stderr"} {
		t.Run(field, func(t *testing.T) {
			s, ctx := sqltest.Database(t)
			session, e := s.CreateSession(ctx, chatdata.SessionInput{Title: "full receipt integrity"})
			sqltest.Require(t, e)
			w, o, call := admittedProcessFixture(t, s, session.ID)
			original := completionFor(o)
			original.Result.Stdout = strings.Repeat("汉", 12000) + "ORIGINAL_STDOUT_TAIL"
			original.Result.Stderr = strings.Repeat("😀", 9000) + "ORIGINAL_STDERR_TAIL"
			tail, chars := "宿主捕获的最终合并尾部", utf8.RuneCountInString(original.Result.Stdout)+utf8.RuneCountInString(original.Result.Stderr)
			original.Result.OutputTail, original.Result.OutputChars = &tail, &chars
			sqltest.Require(t, s.CommitProcessReply(ctx, original))
			wire, found, e := s.ProcessToolReply(ctx, w, call)
			sqltest.Require(t, e)
			if !found {
				t.Fatal("missing original reply")
			}
			changed := original
			if field == "stdout" {
				changed.Result.Stdout += "CHANGED_SUFFIX"
			} else {
				changed.Result.Stderr += "CHANGED_SUFFIX"
			}
			a, _ := json.Marshal(processrun.ToolReply(original.Result))
			b, _ := json.Marshal(processrun.ToolReply(changed.Result))
			if string(a) != string(b) {
				t.Fatal("fixture changed visible wire")
			}
			if e = s.CommitProcessReply(ctx, changed); !errors.Is(e, recorderr.ErrConflict) {
				t.Fatalf("full terminal hash mismatch was hidden by truncation: %v", e)
			}
			// Rejected replacement must not damage the initial exact reply or hash.
			sqltest.Require(t, s.CommitProcessReply(ctx, original))
			sqltest.Require(t, s.ReceiveProcessCompletion(ctx, original))
			again, found, e := s.ProcessToolReply(ctx, w, call)
			sqltest.Require(t, e)
			if !found || again != wire {
				t.Fatal("tail conflict altered reply")
			}
			rows, e := s.ProcessResults(ctx, w, 0)
			sqltest.Require(t, e)
			if len(rows) != 0 {
				t.Fatal("inline replay became runtime delivery")
			}
		})
	}
}
