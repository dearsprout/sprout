package process_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	execcontract "github.com/dearsprout/sprout/internal/capabilities/sandbox/exec"
	hostport "github.com/dearsprout/sprout/internal/capabilities/sandbox/host"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	processrun "github.com/dearsprout/sprout/internal/features/process"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/job"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

type recoveryHost struct {
	outcomes map[hostport.Owner]execcontract.Result
	acks     map[hostport.Owner]bool
	starts   int
	failAck  bool
}

func (h *recoveryHost) Start(context.Context, hostport.Owner, hostport.Request) (execcontract.Result, error) {
	h.starts++
	return execcontract.Result{}, errors.New("unexpected execution")
}

func (h *recoveryHost) Outcome(o hostport.Owner) (execcontract.Result, error) {
	if r, ok := h.outcomes[o]; ok {
		return r, nil
	}
	return execcontract.Result{}, execcontract.ErrNotFound
}

func (h *recoveryHost) Ack(o hostport.Owner, _ string) error {
	if h.failAck {
		return errors.New("interrupted ack")
	}
	h.acks[o] = true
	return nil
}

func (h *recoveryHost) Deliver(ctx context.Context, receiver hostport.Receiver) error {
	for o, r := range h.outcomes {
		if h.acks[o] || r.Status == "running" {
			continue
		}
		if err := receiver.ReceiveProcessCompletion(ctx, hostport.Completion{Owner: o, Result: r}); err != nil {
			return err
		}
		if err := h.Ack(o, r.SessionID); err != nil {
			return err
		}
	}
	return nil
}

func TestProcessStartupReconciliationDoesNotReplay(t *testing.T) {
	for _, mode := range []string{"unstarted", "foreground", "ack-lost", "nul"} {
		t.Run(mode, func(t *testing.T) {
			s, ctx := sqltest.Database(t)
			session, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "reconcile"})
			sqltest.Require(t, err)
			work, owner, cp := processFixture(t, s, session.ID)
			host := &recoveryHost{outcomes: map[hostport.Owner]execcontract.Result{}, acks: map[hostport.Owner]bool{}}
			if mode != "unstarted" {
				host.outcomes[owner] = completionFor(owner).Result
			}
			if mode == "nul" {
				r := host.outcomes[owner]
				r.Stdout = "before\x00after"
				host.outcomes[owner] = r
			}
			if mode == "ack-lost" {
				host.failAck = true
				if _, err := processrun.Open(ctx, host, s); err == nil {
					t.Fatal("expected interrupted ack")
				}
				host.failAck = false
			}
			_, err = processrun.Open(ctx, host, s)
			sqltest.Require(t, err)
			_, err = processrun.Open(ctx, host, s)
			sqltest.Require(t, err)
			results, err := s.ProcessResults(ctx, work, 0)
			sqltest.Require(t, err)
			if len(results) != 1 || host.starts != 0 {
				t.Fatal("recovery did not preserve exactly one result")
			}
			if mode == "unstarted" && results[0].Result.FailureKind != "outcome_unknown" {
				t.Fatal("unstarted reported certainty")
			}
			if mode == "nul" && results[0].Result.Stdout != "before\uFFFDafter" {
				t.Fatal("NUL did not settle")
			}
			// A new tool admission cannot revive a settled durable action identity.
			call := cp.Messages[1].Calls()[0]
			cp.Pending = []rttool.Call{call}
			cp.Final = ""
			cp.BeginTool(call.ID, true)
			cp.ProcessResultSeq = results[0].Sequence
			wire, _ := json.Marshal(cp)
			sqltest.Require(t, sqltest.CommitFixture(s, ctx, work, wire))
			if _, err := s.RegisterProcess(ctx, work, call); !errors.Is(err, recorderr.ErrConflict) {
				t.Fatalf("settled action replay: %v", err)
			}
		})
	}
}

func TestProcessChildResultStaysInChild(t *testing.T) {
	s, ctx := sqltest.Database(t)
	session, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "child routing"})
	sqltest.Require(t, err)
	parent, err := s.Submit(ctx, workdata.Submission{SessionID: session.ID, Text: "parent"})
	sqltest.Require(t, err)
	parent, err = s.Claim(ctx, "parent", time.Minute)
	sqltest.Require(t, err)
	child, err := sqltest.SubmitDelegation(s, ctx, parent, workdata.Submission{ID: recorderr.NewID(), SessionID: session.ID, ParentID: parent.ID, Kind: "subagent", Text: "child"})
	sqltest.Require(t, err)
	child, err = s.Claim(ctx, "child", time.Minute)
	sqltest.Require(t, err)
	call := rttool.Call{ToolCall: llm.ToolCall{Arguments: `{"command":"child"}`, ID: recorderr.NewID(), Name: "process.exec"}, Step: 1}
	cp := processCheckpoint(call)
	wire, _ := json.Marshal(cp)
	sqltest.Require(t, sqltest.CommitFixture(s, ctx, child, wire))
	owner, err := s.RegisterProcess(ctx, child, call)
	sqltest.Require(t, err)
	if owner.AgentID != "work:"+child.ID {
		t.Fatal("child bound to root")
	}
	sqltest.Require(t, s.ReceiveProcessCompletion(ctx, completionFor(owner)))
	rs, err := s.ProcessResults(ctx, parent, 0)
	sqltest.Require(t, err)
	if len(rs) != 0 {
		t.Fatal("child output reached root")
	}
	rs, err = s.ProcessResults(ctx, child, 0)
	sqltest.Require(t, err)
	if len(rs) != 1 {
		t.Fatal("child lost result")
	}
	other, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "other"})
	sqltest.Require(t, err)
	wrong := child
	wrong.SessionID = other.ID
	rs, err = s.ProcessResults(ctx, wrong, 0)
	sqltest.Require(t, err)
	if len(rs) != 0 {
		t.Fatal("cross session output")
	}
}

func TestProcessDeletedOwnerRetainsOnlyRoutingTombstone(t *testing.T) {
	for _, received := range []bool{false, true} {
		t.Run(map[bool]string{false: "late", true: "already-received"}[received], func(t *testing.T) {
			s, ctx := sqltest.Database(t)
			_, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "primary"})
			sqltest.Require(t, err)
			side, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "delete me", Kind: chatdata.SessionSideChat})
			sqltest.Require(t, err)
			work, owner, _ := processFixture(t, s, side.ID)
			c := completionFor(owner)
			if received {
				sqltest.Require(t, s.ReceiveProcessCompletion(ctx, c))
			}
			sqltest.Require(t, s.CancelWork(ctx, work.ID))
			sqltest.Require(t, s.DeleteSession(ctx, side.ID))
			sqltest.Require(t, s.ReceiveProcessCompletion(ctx, c))
			sqltest.Require(t, s.ReceiveProcessCompletion(ctx, c))
			var clean bool
			sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT work_id IS NULL AND completion_json IS NULL AND status='discarded' AND length(completion_sha256)=64 FROM process_receipts WHERE action_id=?1`, owner.ActionID).Scan(&clean))
			if !clean {
				t.Fatal("deleted owner retains output or lacks acknowledgement")
			}
			if _, err := s.Claim(ctx, "deleted", time.Minute); !errors.Is(err, job.ErrNoWork) {
				t.Fatalf("deleted owner woke: %v", err)
			}
		})
	}
}

func (h *recoveryHost) Await(_ context.Context, owner hostport.Owner, _ string, _ int) (execcontract.Result, error) {
	return h.Outcome(owner)
}

func (h *recoveryHost) Kill(_ context.Context, owner hostport.Owner, _ string) (execcontract.Result, error) {
	return h.Outcome(owner)
}

func (h *recoveryHost) PendingStops() []hostport.Owner { return nil }
