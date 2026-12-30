package process_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	sqlite "github.com/dearsprout/sprout/internal/adapters/sqlite"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	execcontract "github.com/dearsprout/sprout/internal/capabilities/sandbox/exec"
	hostport "github.com/dearsprout/sprout/internal/capabilities/sandbox/host"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	prompt "github.com/dearsprout/sprout/internal/features/prompts"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/job"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	"github.com/dearsprout/sprout/internal/shared/toolresult"
)

func processCheckpoint(call rttool.Call) sqltest.RunFixture {
	cp := sqltest.RunFixture{Version: 1,
		System:   "fixture",
		Rounds:   1,
		Messages: []runagent.Item{runagent.Text("user", "synthetic process task"), runagent.Assistant("", []rttool.Call{call}...)},
		Pending:  []rttool.Call{call},
	}
	cp.BeginTool(call.ID, true)
	return cp
}

func processFixture(t *testing.T, s *sqlite.Store, session string) (workdata.Work, hostport.Owner, sqltest.RunFixture) {
	t.Helper()
	return registerProcessFixture(t, s, session, true)
}

func registerProcessFixture(t *testing.T, s *sqlite.Store, session string, reply bool) (workdata.Work, hostport.Owner, sqltest.RunFixture) {
	t.Helper()
	ctx := t.Context()
	work, err := s.Submit(ctx, workdata.Submission{SessionID: session, Text: "synthetic process task"})
	sqltest.Require(t, err)
	work, err = s.Claim(ctx, "process-test", time.Minute)
	sqltest.Require(t, err)
	snapshot, err := json.Marshal(prompt.Defaults())
	sqltest.Require(t, err)
	_, err = s.PinWorkPrompts(ctx, work, snapshot)
	sqltest.Require(t, err)
	call := rttool.Call{ToolCall: llm.ToolCall{Arguments: `{"command":"echo synthetic"}`, ID: recorderr.NewID(), Name: "process.exec"}, Step: 1}
	cp := processCheckpoint(call)
	wire, err := json.Marshal(cp)
	sqltest.Require(t, err)
	sqltest.Require(t, sqltest.CommitFixture(s, ctx, work, wire))
	owner, err := s.RegisterProcess(ctx, work, call)
	sqltest.Require(t, err)
	if !reply {
		return work, owner, cp
	}
	cp.ClearTool()
	cp.Pending = nil
	cp.Messages = append(cp.Messages, runagent.ToolResult(call.ID, call.Step, toolresult.ToolCompleted, `{"status":"running"}`))
	cp.Final = "provisional response"
	wire, err = json.Marshal(cp)
	sqltest.Require(t, err)
	sqltest.Require(t, sqltest.CommitFixture(s, ctx, work, wire))
	return work, owner, cp
}

func completionFor(owner hostport.Owner) hostport.Completion {
	zero := 0
	return hostport.Completion{Owner: owner, Result: execcontract.Result{SessionID: hostport.ProcessID(owner), Status: "completed", ExitCode: &zero, Stdout: "synthetic stdout", Stderr: "synthetic stderr", Cwd: "/srv/shared/assistant/workspace"}}
}

func TestProcessReceiptPrivateWakeAndReplay(t *testing.T) {
	s, ctx := sqltest.Database(t)
	session, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "process"})
	sqltest.Require(t, err)
	work, owner, cp := processFixture(t, s, session.ID)
	if err := s.Finish(ctx, work, "too early", ""); !errors.Is(err, recorderr.ErrConflict) {
		t.Fatalf("unfinished process bypassed finish: %v", err)
	}
	wire, _ := json.Marshal(cp)
	parked, err := s.ParkProcesses(ctx, work, sqltest.Turn(wire))
	sqltest.Require(t, err)
	if !parked {
		t.Fatal("not parked")
	}
	if _, err := s.Claim(ctx, "idle", time.Minute); !errors.Is(err, job.ErrNoWork) {
		t.Fatalf("parked claimed: %v", err)
	}
	c := completionFor(owner)
	sqltest.Require(t, s.ReceiveProcessCompletion(ctx, c))
	sqltest.Require(t, s.ReceiveProcessCompletion(ctx, c))
	wrong := c
	wrong.Owner.AgentID = "wrong"
	wrong.Result.SessionID = hostport.ProcessID(wrong.Owner)
	if err := s.ReceiveProcessCompletion(ctx, wrong); !errors.Is(err, recorderr.ErrNotFound) {
		t.Fatalf("foreign owner: %v", err)
	}
	changed := c
	changed.Result.Stdout = "changed"
	if err := s.ReceiveProcessCompletion(ctx, changed); !errors.Is(err, recorderr.ErrConflict) {
		t.Fatalf("changed replay: %v", err)
	}
	work, err = s.Claim(ctx, "resumed", time.Minute)
	sqltest.Require(t, err)
	if err := s.Finish(ctx, work, "unread", ""); !errors.Is(err, workdata.ErrProcessResultPending) {
		t.Fatalf("unread bypassed: %v", err)
	}
	results, err := s.ProcessResults(ctx, work, 0)
	sqltest.Require(t, err)
	if len(results) != 1 || results[0].Result.Stdout != c.Result.Stdout {
		t.Fatal("completion missing")
	}
	// Checkpoint save is the consumption acknowledgement; rereads before it are
	// deliberate, and no independent ack can skip a crash before model context.
	again, err := s.ProcessResults(ctx, work, 0)
	sqltest.Require(t, err)
	if len(again) != 1 || again[0].Sequence != results[0].Sequence {
		t.Fatal("unstable receipt")
	}
	cp.ProcessResultSeq = results[0].Sequence
	wire, _ = json.Marshal(cp)
	sqltest.Require(t, sqltest.CommitFixture(s, ctx, work, wire))
	sqltest.Require(t, s.Finish(ctx, work, "finished", ""))
	sqltest.Require(t, s.ReceiveProcessCompletion(ctx, c))
	var count int
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, "SELECT count(*) FROM work_inputs WHERE work_id=?1", work.ID).Scan(&count))
	if count != 0 {
		t.Fatal("process became user input")
	}
	messages, err := s.Messages(ctx, session.ID, 100)
	sqltest.Require(t, err)
	for _, m := range messages {
		if m.Text == c.Result.Stdout || m.Text == c.Result.Stderr {
			t.Fatal("private output leaked into history")
		}
	}
	if len(messages) != 2 {
		t.Fatalf("unexpected public messages: %d", len(messages))
	}
	if _, err := s.Claim(ctx, "duplicate", time.Minute); !errors.Is(err, job.ErrNoWork) {
		t.Fatalf("replay woke new turn: %v", err)
	}
}

func TestProcessReceiptLateCancelInlineAndToolFence(t *testing.T) {
	for _, mode := range []string{"cancel", "inline", "fence", "input"} {
		t.Run(mode, func(t *testing.T) {
			s, ctx := sqltest.Database(t)
			session, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "process"})
			sqltest.Require(t, err)
			work, owner, cp := processFixture(t, s, session.ID)
			c := completionFor(owner)
			switch mode {
			case "cancel":
				sqltest.Require(t, s.CancelWork(ctx, work.ID))
				sqltest.Require(t, s.ReceiveProcessCompletion(ctx, c))
				var d string
				sqltest.Require(t, s.Pool.QueryRowContext(ctx, "SELECT status FROM process_receipts WHERE action_id=?1", owner.ActionID).Scan(&d))
				if d != "discarded" {
					t.Fatal(d)
				}
				if _, err := s.Claim(ctx, "late", time.Minute); !errors.Is(err, job.ErrNoWork) {
					t.Fatalf("cancelled woke: %v", err)
				}
			case "inline":
				sqltest.Require(t, s.SettleProcessInline(ctx, c))
				sqltest.Require(t, s.ReceiveProcessCompletion(ctx, c))
				rs, err := s.ProcessResults(ctx, work, 0)
				sqltest.Require(t, err)
				if len(rs) != 0 {
					t.Fatal("foreground duplicated")
				}
				sqltest.Require(t, s.Finish(ctx, work, "done", ""))
			case "fence":
				sqltest.Require(t, s.ReceiveProcessCompletion(ctx, c))
				next := rttool.Call{ToolCall: llm.ToolCall{Arguments: `{}`, ID: recorderr.NewID(), Name: "file.write"}, Step: 2}
				cp.Pending = []rttool.Call{next}
				cp.Final = ""
				cp.BeginTool(next.ID, true)
				wire, _ := json.Marshal(cp)
				if err := sqltest.CommitFixture(s, ctx, work, wire); !errors.Is(err, workdata.ErrProcessResultPending) {
					t.Fatalf("admitted stale action: %v", err)
				}
			case "input":
				wire, _ := json.Marshal(cp)
				parked, err := s.ParkProcesses(ctx, work, sqltest.Turn(wire))
				sqltest.Require(t, err)
				if !parked {
					t.Fatal("not parked")
				}
				_, err = s.SubmitWorkInput(ctx, session.ID, work.ID, recorderr.NewID(), "new user request")
				sqltest.Require(t, err)
				got, err := s.Claim(ctx, "input", time.Minute)
				sqltest.Require(t, err)
				if got.ID != work.ID {
					t.Fatal("input woke wrong work")
				}
			}
		})
	}
}

func TestProcessReceiptRegistrationRequiresAdmission(t *testing.T) {
	s, ctx := sqltest.Database(t)
	session, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "process"})
	sqltest.Require(t, err)
	w, err := s.Submit(ctx, workdata.Submission{SessionID: session.ID, Text: "request"})
	sqltest.Require(t, err)
	w, err = s.Claim(ctx, "register", time.Minute)
	sqltest.Require(t, err)
	call := rttool.Call{ToolCall: llm.ToolCall{Arguments: `{"command":"synthetic"}`, ID: recorderr.NewID(), Name: "process.exec"}, Step: 1}
	if _, err := s.RegisterProcess(ctx, w, call); !errors.Is(err, recorderr.ErrInvalid) {
		t.Fatalf("missing checkpoint: %v", err)
	}
	cp := processCheckpoint(call)
	wire, _ := json.Marshal(cp)
	sqltest.Require(t, sqltest.CommitFixture(s, ctx, w, wire))
	bad := call
	bad.Arguments = `{"command":"changed"}`
	if _, err := s.RegisterProcess(ctx, w, bad); !errors.Is(err, recorderr.ErrInvalid) {
		t.Fatalf("changed call: %v", err)
	}
	first, err := s.RegisterProcess(ctx, w, call)
	sqltest.Require(t, err)
	second, err := s.RegisterProcess(ctx, w, call)
	sqltest.Require(t, err)
	started := false
	if err := s.StartProcess(ctx, w, first, call, func(context.Context) error { started = true; return nil }); err == nil || started {
		t.Fatal("launch bypassed human approval")
	}
	if first != second {
		t.Fatal("registration not stable")
	}
	stale := w
	stale.Generation++
	if _, err := s.RegisterProcess(ctx, stale, call); !errors.Is(err, job.ErrLease) {
		t.Fatalf("stale lease: %v", err)
	}
}
