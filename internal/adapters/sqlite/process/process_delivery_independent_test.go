package process_test

import (
	"encoding/json"
	"errors"
	"os"
	"sync"
	"testing"
	"time"

	sqlite "github.com/dearsprout/sprout/internal/adapters/sqlite"
	"github.com/dearsprout/sprout/internal/bootstrap/policies"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	execcontract "github.com/dearsprout/sprout/internal/capabilities/sandbox/exec"
	hostport "github.com/dearsprout/sprout/internal/capabilities/sandbox/host"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	processrun "github.com/dearsprout/sprout/internal/features/process"
	prompt "github.com/dearsprout/sprout/internal/features/prompts"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/job"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	"github.com/dearsprout/sprout/internal/shared/toolresult"
)

func independentProcessRegister(t *testing.T, s *sqlite.Store, w workdata.Work, round int) (hostport.Owner, sqltest.RunFixture) {
	t.Helper()
	snapshot, err := json.Marshal(prompt.Defaults())
	sqltest.Require(t, err)
	_, err = s.PinWorkPrompts(t.Context(), w, snapshot)
	sqltest.Require(t, err)
	call := rttool.Call{ToolCall: llm.ToolCall{Arguments: `{"command":"independent fixture"}`, ID: "same-provider-call", Name: "process.exec"}, Step: round}
	cp := sqltest.RunFixture{Version: 1,
		System:   "independent system",
		Rounds:   round,
		Messages: []runagent.Item{runagent.Text("user", "private task"), runagent.Assistant("", []rttool.Call{call}...)},
		Pending:  []rttool.Call{call},
	}
	var sequence int64
	sqltest.Require(t, s.Pool.QueryRowContext(t.Context(), "SELECT COALESCE((checkpoint_json->>'processResultSeq'),0) FROM work_executions WHERE work_id=?1", w.ID).Scan(&sequence))
	cp.ProcessResultSeq = sequence
	cp.BeginTool(call.ID, true)
	raw, _ := json.Marshal(cp)
	sqltest.Require(t, sqltest.CommitFixture(s, t.Context(), w, raw))
	o, e := s.RegisterProcess(t.Context(), w, call)
	sqltest.Require(t, e)
	cp.ClearTool()
	cp.Pending = nil
	cp.Final = "provisional"
	cp.Messages = append(cp.Messages, runagent.ToolResult(call.ID, round, toolresult.ToolCompleted, `{"status":"running"}`))
	raw, _ = json.Marshal(cp)
	sqltest.Require(t, sqltest.CommitFixture(s, t.Context(), w, raw))
	return o, cp
}

func independentCompletion(o hostport.Owner) hostport.Completion {
	return hostport.Completion{Owner: o, Result: execcontract.Result{SessionID: hostport.ProcessID(o), Status: "completed", Stdout: "INDEPENDENT_PRIVATE_OUTPUT"}}
}

func TestIndependentProcessConcurrentReceiptAndFences(t *testing.T) {
	s, ctx := sqltest.Database(t)
	session, e := s.CreateSession(ctx, chatdata.SessionInput{Title: "independent", Kind: chatdata.SessionSideChat})
	sqltest.Require(t, e)
	w, e := s.Submit(ctx, workdata.Submission{SessionID: session.ID, Text: "request"})
	sqltest.Require(t, e)
	w, e = s.Claim(ctx, "independent", time.Minute)
	sqltest.Require(t, e)
	o, cp := independentProcessRegister(t, s, w, 4)
	c := independentCompletion(o)
	var wg sync.WaitGroup
	errs := make(chan error, 24)
	for i := 0; i < 24; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); errs <- s.ReceiveProcessCompletion(ctx, c) }()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		sqltest.Require(t, err)
	}
	var n int
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, "SELECT count(*) FROM process_receipts WHERE work_id=?1 AND status='delivered'", w.ID).Scan(&n))
	if n != 1 {
		t.Fatal(n)
	}
	for i := 0; i < 10; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			if err := s.Finish(ctx, w, "premature", ""); !errors.Is(err, workdata.ErrProcessResultPending) {
				t.Errorf("finish bypass: %v", err)
			}
		}()
		go func() {
			defer wg.Done()
			next := cp
			next.Final = ""
			next.Pending = []rttool.Call{rttool.Call{ToolCall: llm.ToolCall{ID: "new-effect", Name: "file.write"}, Step: 5}}
			next.BeginTool("new-effect", true)
			raw, _ := json.Marshal(next)
			if err := sqltest.CommitFixture(s, ctx, w, raw); !errors.Is(err, workdata.ErrProcessResultPending) {
				t.Errorf("tool bypass: %v", err)
			}
		}()
	}
	wg.Wait()
	results, e := s.ProcessResults(ctx, w, 0)
	sqltest.Require(t, e)
	if len(results) != 1 || results[0].Round != 4 {
		t.Fatal(results)
	}
	cp.ProcessResultSeq = results[0].Sequence
	raw, _ := json.Marshal(cp)
	sqltest.Require(t, sqltest.CommitFixture(s, ctx, w, raw))
	sqltest.Require(t, s.Finish(ctx, w, "finished", ""))
	messages, e := s.Messages(ctx, session.ID, 100)
	sqltest.Require(t, e)
	if len(messages) != 2 {
		t.Fatal("history pollution", len(messages))
	}
	sqltest.Require(t, s.ReceiveProcessCompletion(ctx, c))
}

func TestIndependentProcessMainChildRoundAndSessionIsolation(t *testing.T) {
	s, ctx := sqltest.Database(t)
	session, e := s.CreateSession(ctx, chatdata.SessionInput{Title: "independent", Kind: chatdata.SessionSideChat})
	sqltest.Require(t, e)
	parent, e := s.Submit(ctx, workdata.Submission{SessionID: session.ID, Text: "parent"})
	sqltest.Require(t, e)
	parent = sqltest.ClaimDelegationFixture(t, s, ctx, parent.ID)
	child, e := sqltest.SubmitDelegation(s, ctx, parent, workdata.Submission{ID: recorderr.NewID(), SessionID: session.ID, ParentID: parent.ID, Kind: "subagent", Text: "child"})
	sqltest.Require(t, e)
	child = sqltest.ClaimDelegationFixture(t, s, ctx, child.ID)
	po, pc := independentProcessRegister(t, s, parent, 1)
	co, cc := independentProcessRegister(t, s, child, 1)
	if po.AgentID == co.AgentID || po.ActionID == co.ActionID {
		t.Fatal("shared identity")
	}
	raw, _ := json.Marshal(pc)
	park, e := s.ParkProcesses(ctx, parent, sqltest.Turn(raw))
	sqltest.Require(t, e)
	if !park {
		t.Fatal("parent not parked")
	}
	raw, _ = json.Marshal(cc)
	park, e = s.ParkProcesses(ctx, child, sqltest.Turn(raw))
	sqltest.Require(t, e)
	if !park {
		t.Fatal("child not parked")
	}
	sqltest.Require(t, s.ReceiveProcessCompletion(ctx, independentCompletion(co)))
	child = sqltest.ClaimDelegationFixture(t, s, ctx, child.ID)
	if _, e = s.Claim(ctx, "not-parent", time.Minute); !errors.Is(e, job.ErrNoWork) {
		t.Fatal("child woke parent", e)
	}
	rows, e := s.ProcessResults(ctx, child, 0)
	sqltest.Require(t, e)
	if len(rows) != 1 {
		t.Fatal(rows)
	}
	other, e := s.CreateSession(ctx, chatdata.SessionInput{Title: "other"})
	sqltest.Require(t, e)
	wrong := child
	wrong.SessionID = other.ID
	rows, e = s.ProcessResults(ctx, wrong, 0)
	sqltest.Require(t, e)
	if len(rows) != 0 {
		t.Fatal("cross session")
	}
	sqltest.Require(t, s.ReceiveProcessCompletion(ctx, independentCompletion(po)))
	parent = sqltest.ClaimDelegationFixture(t, s, ctx, parent.ID)
	rows, e = s.ProcessResults(ctx, parent, 0)
	sqltest.Require(t, e)
	if len(rows) != 1 || rows[0].Result.SessionID != hostport.ProcessID(po) {
		t.Fatal("child routed parent", rows)
	}
	pc.ProcessResultSeq = rows[0].Sequence
	raw, _ = json.Marshal(pc)
	sqltest.Require(t, sqltest.CommitFixture(s, ctx, parent, raw))
	o2, _ := independentProcessRegister(t, s, parent, 2)
	if o2.ActionID == po.ActionID {
		t.Fatal("round collision")
	}
}

func TestIndependentProcessCancelArchiveAndLateResult(t *testing.T) {
	for _, archive := range []bool{false, true} {
		t.Run(map[bool]string{false: "cancel", true: "archive"}[archive], func(t *testing.T) {
			s, ctx := sqltest.Database(t)
			session, e := s.CreateSession(ctx, chatdata.SessionInput{Title: "independent", Kind: chatdata.SessionSideChat})
			sqltest.Require(t, e)
			w, e := s.Submit(ctx, workdata.Submission{SessionID: session.ID, Text: "request"})
			sqltest.Require(t, e)
			w = sqltest.ClaimDelegationFixture(t, s, ctx, w.ID)
			o, _ := independentProcessRegister(t, s, w, 1)
			sqltest.Require(t, s.CancelWork(ctx, w.ID))
			if archive {
				yes := true
				_, e = s.ChangeSession(ctx, session.ID, chatdata.SessionChange{Archived: &yes})
				sqltest.Require(t, e)
			}
			c := independentCompletion(o)
			sqltest.Require(t, s.ReceiveProcessCompletion(ctx, c))
			sqltest.Require(t, s.ReceiveProcessCompletion(ctx, c))
			var disposition string
			sqltest.Require(t, s.Pool.QueryRowContext(ctx, "SELECT status FROM process_receipts WHERE action_id=?1", o.ActionID).Scan(&disposition))
			if disposition != "discarded" {
				t.Fatal(disposition)
			}
			if _, e = s.Claim(ctx, "late", time.Minute); !errors.Is(e, job.ErrNoWork) {
				t.Fatal("revived", e)
			}
		})
	}
}

func TestIndependentProcessReopenBeforeAckAndAbsentIntent(t *testing.T) {
	for _, absent := range []bool{false, true} {
		t.Run(map[bool]string{false: "ack-lost", true: "absent"}[absent], func(t *testing.T) {
			s, ctx := sqltest.Database(t)
			session, e := s.CreateSession(ctx, chatdata.SessionInput{Title: "independent", Kind: chatdata.SessionSideChat})
			sqltest.Require(t, e)
			w, e := s.Submit(ctx, workdata.Submission{SessionID: session.ID, Text: "request"})
			sqltest.Require(t, e)
			w = sqltest.ClaimDelegationFixture(t, s, ctx, w.ID)
			o, cp := independentProcessRegister(t, s, w, 7)
			host := &recoveryHost{outcomes: map[hostport.Owner]execcontract.Result{}, acks: map[hostport.Owner]bool{}, failAck: !absent}
			if !absent {
				host.outcomes[o] = independentCompletion(o).Result
			}
			_, e = processrun.Open(ctx, host, s)
			if !absent && e == nil {
				t.Fatal("ack failure lost")
			}
			if absent {
				sqltest.Require(t, e)
			}
			// Fresh pool and coordinator exercise durable database state, no process execution.
			reopened, e := sqlite.Open(ctx, os.Getenv("SPROUT_TEST_DATABASE_PATH"), policies.New())
			sqltest.Require(t, e)
			defer reopened.Close()
			host.failAck = false
			_, e = processrun.Open(ctx, host, reopened)
			sqltest.Require(t, e)
			rows, e := reopened.ProcessResults(ctx, w, 0)
			sqltest.Require(t, e)
			if len(rows) != 1 || host.starts != 0 {
				t.Fatal("replayed", rows, host.starts)
			}
			if absent && rows[0].Result.FailureKind != "outcome_unknown" {
				t.Fatal("certainty fabricated")
			}
			cp.ProcessResultSeq = rows[0].Sequence
			raw, _ := json.Marshal(cp)
			sqltest.Require(t, sqltest.CommitFixture(reopened, ctx, w, raw))
			rows, e = reopened.ProcessResults(ctx, w, cp.ProcessResultSeq)
			sqltest.Require(t, e)
			if len(rows) != 0 {
				t.Fatal("already consumed replay")
			}
		})
	}
}

func TestIndependentProcessParkCompletionRace(t *testing.T) {
	s, ctx := sqltest.Database(t)
	session, e := s.CreateSession(ctx, chatdata.SessionInput{Title: "race"})
	sqltest.Require(t, e)
	w, e := s.Submit(ctx, workdata.Submission{SessionID: session.ID, Text: "race"})
	sqltest.Require(t, e)
	w = sqltest.ClaimDelegationFixture(t, s, ctx, w.ID)
	for i := 1; i <= 16; i++ {
		o, cp := independentProcessRegister(t, s, w, i)
		raw, _ := json.Marshal(cp)
		start := make(chan struct{})
		type answer struct {
			park bool
			err  error
		}
		parked := make(chan answer, 1)
		delivered := make(chan error, 1)
		go func() { <-start; p, e := s.ParkProcesses(ctx, w, sqltest.Turn(raw)); parked <- answer{p, e} }()
		go func() { <-start; delivered <- s.ReceiveProcessCompletion(ctx, independentCompletion(o)) }()
		close(start)
		p := <-parked
		sqltest.Require(t, <-delivered)
		if p.park {
			sqltest.Require(t, p.err)
			w = sqltest.ClaimDelegationFixture(t, s, ctx, w.ID)
		} else if !errors.Is(p.err, workdata.ErrProcessResultPending) {
			t.Fatal("race neither parked nor pending", p.err)
		}
		rows, e := s.ProcessResults(ctx, w, 0)
		sqltest.Require(t, e)
		if len(rows) != i {
			t.Fatal("lost wake/result", i, len(rows))
		}
		cp.ProcessResultSeq = rows[len(rows)-1].Sequence
		raw, _ = json.Marshal(cp)
		sqltest.Require(t, sqltest.CommitFixture(s, ctx, w, raw))
	}
}

func TestIndependentProcessDeletedConversationTombstones(t *testing.T) {
	for _, before := range []bool{false, true} {
		t.Run(map[bool]string{false: "deleted-before-receipt", true: "deleted-after-receipt"}[before], func(t *testing.T) {
			s, ctx := sqltest.Database(t)
			session, e := s.CreateSession(ctx, chatdata.SessionInput{Kind: chatdata.SessionSideChat, Title: "delete"})
			sqltest.Require(t, e)
			w, e := s.Submit(ctx, workdata.Submission{SessionID: session.ID, Text: "delete"})
			sqltest.Require(t, e)
			w = sqltest.ClaimDelegationFixture(t, s, ctx, w.ID)
			o, _ := independentProcessRegister(t, s, w, 2)
			c := independentCompletion(o)
			if before {
				sqltest.Require(t, s.ReceiveProcessCompletion(ctx, c))
			}
			sqltest.Require(t, s.CancelWork(ctx, w.ID))
			sqltest.Require(t, s.DeleteSession(ctx, session.ID))
			for i := 0; i < 4; i++ {
				sqltest.Require(t, s.ReceiveProcessCompletion(ctx, c))
			}
			var clean bool
			sqltest.Require(t, s.Pool.QueryRowContext(ctx, "SELECT work_id IS NULL AND completion_json IS NULL AND status='discarded' AND length(completion_sha256)=64 FROM process_receipts WHERE action_id=?1", o.ActionID).Scan(&clean))
			if !clean {
				t.Fatal("deleted content retained")
			}
			c.Result.Stdout = "changed"
			if err := s.ReceiveProcessCompletion(ctx, c); !errors.Is(err, recorderr.ErrConflict) {
				t.Fatal("changed late receipt accepted", err)
			}
			if _, e = s.Claim(ctx, "deleted", time.Minute); !errors.Is(e, job.ErrNoWork) {
				t.Fatal("deleted conversation revived", e)
			}
			var count int
			sqltest.Require(t, s.Pool.QueryRowContext(ctx, "SELECT count(*) FROM active_sessions WHERE session_id=?1", session.ID).Scan(&count))
			if count != 0 {
				t.Fatal("session re-created")
			}
		})
	}
}

func TestIndependentProcessDeliveryCursorUsesArrivalOrder(t *testing.T) {
	s, ctx := sqltest.Database(t)
	session, e := s.CreateSession(ctx, chatdata.SessionInput{Title: "order"})
	sqltest.Require(t, e)
	w, e := s.Submit(ctx, workdata.Submission{SessionID: session.ID, Text: "order"})
	sqltest.Require(t, e)
	w = sqltest.ClaimDelegationFixture(t, s, ctx, w.ID)
	owners := []hostport.Owner{}
	for i := 1; i <= 20; i++ {
		o, _ := independentProcessRegister(t, s, w, i)
		owners = append(owners, o)
	}
	// Finish in reverse registration order: a registration cursor would lose data.
	for i := 19; i >= 0; i-- {
		sqltest.Require(t, s.ReceiveProcessCompletion(ctx, independentCompletion(owners[i])))
	}
	rows, e := s.ProcessResults(ctx, w, 0)
	sqltest.Require(t, e)
	if len(rows) != 16 || rows[0].Round != 20 || rows[15].Round != 5 {
		t.Fatal("incorrect first page", rows)
	}
	after := rows[15].Sequence
	rows, e = s.ProcessResults(ctx, w, after)
	sqltest.Require(t, e)
	if len(rows) != 4 || rows[0].Round != 4 || rows[3].Round != 1 {
		t.Fatal("incorrect next page", rows)
	}
}
