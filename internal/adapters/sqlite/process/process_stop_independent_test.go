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
	execcontract "github.com/dearsprout/sprout/internal/capabilities/sandbox/exec"
	hostport "github.com/dearsprout/sprout/internal/capabilities/sandbox/host"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	processrun "github.com/dearsprout/sprout/internal/features/process"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

// This host models the private boundary only. It does not assert Linux behavior.
type independentStopHost struct {
	mu            sync.Mutex
	results       map[hostport.Owner]execcontract.Result
	acked         map[hostport.Owner]bool
	stops         map[hostport.Owner]bool
	starts, kills int
	failKill      bool
	awaitEntered  chan struct{}
	awaitRelease  chan struct{}
	startEntered  chan struct{}
	startRelease  chan struct{}
}

func newIndependentStopHost() *independentStopHost {
	return &independentStopHost{results: map[hostport.Owner]execcontract.Result{}, acked: map[hostport.Owner]bool{}, stops: map[hostport.Owner]bool{}}
}

func (h *independentStopHost) Start(_ context.Context, o hostport.Owner, _ hostport.Request) (execcontract.Result, error) {
	h.mu.Lock()
	h.starts++
	r, ok := h.results[o]
	if !ok {
		r = execcontract.Result{SessionID: hostport.ProcessID(o), Status: "running"}
		h.results[o] = r
	}
	h.mu.Unlock()
	if h.startEntered != nil {
		close(h.startEntered)
		<-h.startRelease
	}
	return r, nil
}

func (h *independentStopHost) Await(ctx context.Context, o hostport.Owner, _ string, _ int) (execcontract.Result, error) {
	if h.awaitEntered != nil {
		close(h.awaitEntered)
		select {
		case <-h.awaitRelease:
		case <-ctx.Done():
			return execcontract.Result{}, ctx.Err()
		}
	}
	return h.Outcome(o)
}

func (h *independentStopHost) Outcome(o hostport.Owner) (execcontract.Result, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	r, ok := h.results[o]
	if !ok {
		return r, execcontract.ErrNotFound
	}
	return r, nil
}

func (h *independentStopHost) Kill(_ context.Context, o hostport.Owner, _ string) (execcontract.Result, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.kills++
	h.stops[o] = true
	if h.failKill {
		return execcontract.Result{}, context.DeadlineExceeded
	}
	r := h.results[o]
	r.Status = "failed"
	r.FailureKind = "killed"
	h.results[o] = r
	delete(h.stops, o)
	return r, nil
}

func (h *independentStopHost) PendingStops() []hostport.Owner {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []hostport.Owner
	for o := range h.stops {
		out = append(out, o)
	}
	return out
}

func (h *independentStopHost) Ack(o hostport.Owner, _ string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.acked[o] = true
	return nil
}

func (h *independentStopHost) Deliver(ctx context.Context, receiver hostport.Receiver) error {
	h.mu.Lock()
	var out []hostport.Completion
	for o, r := range h.results {
		if r.Status != "running" && !h.acked[o] {
			out = append(out, hostport.Completion{Owner: o, Result: r})
		}
	}
	h.mu.Unlock()
	for _, c := range out {
		if err := receiver.ReceiveProcessCompletion(ctx, c); err != nil {
			return err
		}
		if err := h.Ack(c.Owner, c.Result.SessionID); err != nil {
			return err
		}
	}
	return nil
}

func (h *independentStopHost) seed(o hostport.Owner, status string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.results[o] = execcontract.Result{SessionID: hostport.ProcessID(o), Status: status, Stdout: "independent synthetic output"}
}

func independentStopAdmit(t *testing.T, s *sqlite.Store, w workdata.Work) (hostport.Owner, rttool.Call) {
	t.Helper()
	call := rttool.Call{ToolCall: llm.ToolCall{Arguments: `{"command":"synthetic"}`, ID: recorderr.NewID(), Name: "process.exec"}, Step: 1}
	raw, _ := json.Marshal(processCheckpoint(call))
	sqltest.Require(t, sqltest.CommitFixture(s, t.Context(), w, raw))
	o, e := s.RegisterProcess(t.Context(), w, call)
	sqltest.Require(t, e)
	return o, call
}

func TestIndependentStopExactAdmission(t *testing.T) {
	for _, mode := range []string{"args", "name", "inflight", "step", "agent", "session", "round", "new-input"} {
		t.Run(mode, func(t *testing.T) {
			s, ctx := sqltest.Database(t)
			session, e := s.CreateSession(ctx, chatdata.SessionInput{Title: "exact admission"})
			sqltest.Require(t, e)
			w, o, call := admittedProcessFixture(t, s, session.ID)
			cp := processCheckpoint(call)
			switch mode {
			case "args":
				cp.Pending[0].Arguments = `{"command":"replacement"}`
			case "name":
				cp.Pending[0].Name = "file.read"
			case "inflight":
				cp.ToolInFlight = "different"
			case "step":
				cp.Pending[0].Step++
			case "agent":
				o.AgentID = "foreign"
			case "session":
				o.SessionID = "foreign"
			case "round":
				call.Step++
			case "new-input":
				_, e = s.SubmitWorkInput(ctx, session.ID, w.ID, recorderr.NewID(), "new instruction")
				sqltest.Require(t, e)
			}
			if mode == "args" || mode == "name" || mode == "inflight" || mode == "step" {
				raw, _ := json.Marshal(cp)
				_, e = s.Pool.ExecContext(ctx, "UPDATE work_executions SET checkpoint_json=?2 WHERE work_id=?1", w.ID, string(raw))
				sqltest.Require(t, e)
			}
			started := false
			e = s.StartProcess(ctx, w, o, call, func(context.Context) error { started = true; return nil })
			if e == nil || started {
				t.Fatalf("stale admission passed: mode=%s err=%v started=%v", mode, e, started)
			}
		})
	}
}

func TestIndependentStopForegroundDoesNotHoldDatabaseLock(t *testing.T) {
	s, ctx := sqltest.Database(t)
	h := newIndependentStopHost()
	h.awaitEntered = make(chan struct{})
	h.awaitRelease = make(chan struct{})
	c, e := processrun.Open(ctx, h, s)
	sqltest.Require(t, e)
	session, e := s.CreateSession(ctx, chatdata.SessionInput{Title: "foreground"})
	sqltest.Require(t, e)
	w, o, call := admittedProcessFixture(t, s, session.ID)
	done := make(chan error, 1)
	go func() { _, e := c.Exec(ctx, w, call); done <- e }()
	select {
	case <-h.awaitEntered:
	case <-time.After(3 * time.Second):
		t.Fatal("await not entered")
	}
	cancelCtx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	sqltest.Require(t, s.CancelWork(cancelCtx, w.ID))
	sqltest.Require(t, c.StopRevoked(ctx))
	close(h.awaitRelease)
	sqltest.Require(t, <-done)
	sqltest.Require(t, c.StopRevoked(ctx))
	r, e := h.Outcome(o)
	sqltest.Require(t, e)
	if r.Status != "failed" {
		t.Fatal("cancel did not stop")
	}
	var disposition string
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, "SELECT status FROM process_receipts WHERE action_id=?1", o.ActionID).Scan(&disposition))
	if disposition != "discarded" {
		t.Fatal(disposition)
	}
}

type independentCommitFailureStore struct{ *sqlite.Store }

func (s independentCommitFailureStore) StartProcess(ctx context.Context, w workdata.Work, o hostport.Owner, call rttool.Call, start func(context.Context) error) error {
	child, cancel := context.WithCancel(ctx)
	defer cancel()
	return s.Store.StartProcess(child, w, o, call, func(c context.Context) error { err := start(c); cancel(); return err })
}

func TestIndependentStopFailedCommitKillTimeoutRetries(t *testing.T) {
	s, ctx := sqltest.Database(t)
	h := newIndependentStopHost()
	c, e := processrun.Open(ctx, h, independentCommitFailureStore{s})
	sqltest.Require(t, e)
	session, e := s.CreateSession(ctx, chatdata.SessionInput{Title: "commit failure"})
	sqltest.Require(t, e)
	w, o, call := admittedProcessFixture(t, s, session.ID)
	h.failKill = true
	_, e = c.Exec(ctx, w, call)
	if !errors.Is(e, context.Canceled) || !errors.Is(e, context.DeadlineExceeded) {
		t.Fatalf("failure missing: %v", e)
	}
	if len(h.PendingStops()) != 1 {
		t.Fatal("stop intent missing")
	}
	pending, e := s.ProcessStops(ctx)
	sqltest.Require(t, e)
	if len(pending) != 0 {
		t.Fatal("fixture expected host-only stop")
	}
	// Real failed DB commit, synthetic persisted host stop and timeout. A new
	// coordinator must retry the host stop before database reconciliation.
	h.failKill = false
	_, e = processrun.Open(ctx, h, s)
	sqltest.Require(t, e)
	rows, e := s.ProcessResults(ctx, w, 0)
	sqltest.Require(t, e)
	if len(rows) != 1 || rows[0].Result.FailureKind != "killed" || h.starts != 1 || h.kills != 2 || !h.acked[o] {
		t.Fatalf("retry failed: results=%v starts=%d kills=%d", rows, h.starts, h.kills)
	}
}

func TestIndependentStopRetirementReopenAndReplay(t *testing.T) {
	for _, mode := range []string{"cancel", "revoke", "delete", "missing", "kill-timeout"} {
		t.Run(mode, func(t *testing.T) {
			s, ctx := sqltest.Database(t)
			_, e := s.CreateSession(ctx, chatdata.SessionInput{Title: "primary"})
			sqltest.Require(t, e)
			side, e := s.CreateSession(ctx, chatdata.SessionInput{Title: "retired", Kind: chatdata.SessionSideChat})
			sqltest.Require(t, e)
			w, o, call := admittedProcessFixture(t, s, side.ID)
			h := newIndependentStopHost()
			if mode != "missing" {
				h.seed(o, "running")
			}
			foreign := hostport.Owner{SessionID: side.ID, AgentID: "foreign-agent", ActionID: "foreign"}
			h.seed(foreign, "running")
			if mode == "revoke" {
				sqltest.Require(t, s.RevokeProcess(ctx, o))
			} else {
				sqltest.Require(t, s.CancelWork(ctx, w.ID))
			}
			if mode == "delete" {
				sqltest.Require(t, s.DeleteSession(ctx, side.ID))
			}
			reopened, e := sqlite.Open(ctx, os.Getenv("SPROUT_TEST_DATABASE_PATH"), policies.New())
			sqltest.Require(t, e)
			defer reopened.Close()
			if mode == "kill-timeout" {
				h.failKill = true
				_, e = processrun.Open(ctx, h, reopened)
				if !errors.Is(e, context.DeadlineExceeded) {
					t.Fatal(e)
				}
				stops, e := reopened.ProcessStops(ctx)
				sqltest.Require(t, e)
				if len(stops) != 1 {
					t.Fatal("lost stop on timeout")
				}
				h.failKill = false
			}
			_, e = processrun.Open(ctx, h, reopened)
			sqltest.Require(t, e)
			_, e = processrun.Open(ctx, h, reopened)
			sqltest.Require(t, e)
			stops, e := reopened.ProcessStops(ctx)
			sqltest.Require(t, e)
			if len(stops) != 0 || h.starts != 0 {
				t.Fatal("recovery replayed start or left stop")
			}
			if _, e = reopened.RegisterProcess(ctx, w, call); e == nil {
				t.Fatal("retired action replayed")
			}
			var disposition string
			var hashed, cleared bool
			sqltest.Require(t, reopened.Pool.QueryRowContext(ctx, "SELECT status,completion_sha256 IS NOT NULL,completion_json IS NULL FROM process_receipts WHERE action_id=?1", o.ActionID).Scan(&disposition, &hashed, &cleared))
			want := "discarded"
			if mode == "revoke" {
				want = "delivered"
			}
			if disposition != want || !hashed || mode == "delete" && !cleared {
				t.Fatalf("bad receipt %s hash=%v cleared=%v", disposition, hashed, cleared)
			}
			fr, e := h.Outcome(foreign)
			sqltest.Require(t, e)
			if fr.Status != "running" {
				t.Fatal("foreign agent killed")
			}
		})
	}
}

func TestIndependentStopChildAndSessionIsolation(t *testing.T) {
	s, ctx := sqltest.Database(t)
	session, e := s.CreateSession(ctx, chatdata.SessionInput{Title: "parent"})
	sqltest.Require(t, e)
	parent, po, _ := admittedProcessFixture(t, s, session.ID)
	child, e := sqltest.SubmitDelegation(s, ctx, parent, workdata.Submission{ID: recorderr.NewID(), SessionID: session.ID, ParentID: parent.ID, Kind: "subagent", Text: "child"})
	sqltest.Require(t, e)
	child = sqltest.ClaimDelegationFixture(t, s, ctx, child.ID)
	co, _ := independentStopAdmit(t, s, child)
	other, e := s.CreateSession(ctx, chatdata.SessionInput{Title: "other"})
	sqltest.Require(t, e)
	_, oo, _ := admittedProcessFixture(t, s, other.ID)
	h := newIndependentStopHost()
	for _, o := range []hostport.Owner{po, co, oo} {
		h.seed(o, "running")
	}
	wrong := co
	wrong.AgentID = po.AgentID
	if e = s.RevokeProcess(ctx, wrong); !errors.Is(e, recorderr.ErrNotFound) {
		t.Fatal("wrong owner revoked", e)
	}
	sqltest.Require(t, s.CancelWork(ctx, child.ID))
	_, e = processrun.Open(ctx, h, s)
	sqltest.Require(t, e)
	for _, o := range []hostport.Owner{po, oo} {
		r, e := h.Outcome(o)
		sqltest.Require(t, e)
		if r.Status != "running" {
			t.Fatal("unrelated process stopped")
		}
	}
	r, e := h.Outcome(co)
	sqltest.Require(t, e)
	if r.Status != "failed" {
		t.Fatal("child still running")
	}
	rows, e := s.ProcessResults(ctx, parent, 0)
	sqltest.Require(t, e)
	if len(rows) != 0 {
		t.Fatal("child result leaked into parent")
	}
}

type independentRegisterWindowStore struct {
	*sqlite.Store
	entered, release chan struct{}
}

func (s independentRegisterWindowStore) RegisterProcess(ctx context.Context, w workdata.Work, call rttool.Call) (hostport.Owner, error) {
	o, e := s.Store.RegisterProcess(ctx, w, call)
	close(s.entered)
	<-s.release
	return o, e
}

func TestIndependentStopOldReceiptCannotOvertakeRetry(t *testing.T) {
	s, ctx := sqltest.Database(t)
	h := newIndependentStopHost()
	wrap := independentRegisterWindowStore{s, make(chan struct{}), make(chan struct{})}
	c, e := processrun.Open(ctx, h, wrap)
	sqltest.Require(t, e)
	session, e := s.CreateSession(ctx, chatdata.SessionInput{Title: "retry"})
	sqltest.Require(t, e)
	w, o, call := admittedProcessFixture(t, s, session.ID)
	h.seed(o, "completed")
	h.startEntered = make(chan struct{})
	h.startRelease = make(chan struct{})
	execDone := make(chan error, 1)
	go func() { _, e := c.Exec(ctx, w, call); execDone <- e }()
	<-wrap.entered
	delivered := make(chan error, 1)
	go func() { delivered <- h.Deliver(ctx, c) }()
	select {
	case e := <-delivered:
		t.Fatalf("delivery crossed registration lock: %v", e)
	case <-time.After(30 * time.Millisecond):
	}
	close(wrap.release)
	<-h.startEntered
	select {
	case e := <-delivered:
		if !errors.Is(e, execcontract.ErrBusy) {
			t.Fatal(e)
		}
	case <-time.After(time.Second):
		t.Fatal("delivery stuck")
	}
	close(h.startRelease)
	sqltest.Require(t, <-execDone)
	sqltest.Require(t, h.Deliver(ctx, c))
	var disposition string
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, "SELECT status FROM process_receipts WHERE action_id=?1", o.ActionID).Scan(&disposition))
	if disposition != "inline" {
		t.Fatal("duplicate notification", disposition)
	}
	rows, e := s.ProcessResults(ctx, w, 0)
	sqltest.Require(t, e)
	if len(rows) != 0 {
		t.Fatal("foreground result also delivered")
	}
}
