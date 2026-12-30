package process_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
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
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
	permissions "github.com/dearsprout/sprout/internal/security/review/permission"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func consumedExecFixture(t *testing.T, s *sqlite.Store, w workdata.Work, call rttool.Call) {
	t.Helper()
	_, err := s.Pool.ExecContext(t.Context(), `INSERT INTO approvals
 (approval_id,session_id,work_id,action_key,action_sha256,action_name,origin,summary,category,scope_id,expires_at,status,decision,consumed_at)
 VALUES(?1,?2,?3,?4,lower(hex(?5)),'process.exec','local','test','exec','exec',utc_now(),'consumed','allow_once',utc_now())`,
		recorderr.NewID(), w.SessionID, w.ID, fmt.Sprintf("%d:%s", call.Step, call.ID), processdata.CallDigest(call))
	sqltest.Require(t, err)
}

func admittedProcessFixture(t *testing.T, s *sqlite.Store, session string) (workdata.Work, hostport.Owner, rttool.Call) {
	work, owner, cp := registerProcessFixture(t, s, session, false)
	call := cp.Messages[1].Calls()[0]
	consumedExecFixture(t, s, work, call)
	return work, owner, call
}

func TestProcessStartCancellationFence(t *testing.T) {
	for _, first := range []string{"cancel", "launch", "revoke", "new-input", "stale-checkpoint"} {
		t.Run(first, func(t *testing.T) {
			s, ctx := sqltest.Database(t)
			session, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "start fence"})
			sqltest.Require(t, err)
			work, owner, call := admittedProcessFixture(t, s, session.ID)
			var launched atomic.Int32
			switch first {
			case "cancel":
				sqltest.Require(t, s.CancelWork(ctx, work.ID))
			case "revoke":
				sqltest.Require(t, s.RevokeProcess(ctx, owner))
				sqltest.Require(t, s.RevokeProcess(ctx, owner))
			case "new-input":
				_, err = s.SubmitWorkInput(ctx, session.ID, work.ID, recorderr.NewID(), "stop before starting")
				sqltest.Require(t, err)
			case "stale-checkpoint":
				wire := json.RawMessage(`{"version":1,"system":"fixture","messages":[{"role":"user","text":"changed"}],"deferredTools":true,"rounds":2}`)
				sqltest.Require(t, sqltest.CommitFixture(s, ctx, work, wire))
			case "launch":
				started, release := make(chan struct{}), make(chan struct{})
				startDone, cancelDone := make(chan error, 1), make(chan error, 1)
				go func() {
					startDone <- s.StartProcess(ctx, work, owner, call, func(context.Context) error { launched.Add(1); close(started); <-release; return nil })
				}()
				<-started
				go func() { cancelDone <- s.CancelWork(ctx, work.ID) }()
				select {
				case err := <-cancelDone:
					t.Fatalf("cancel overtook active start fence: %v", err)
				case <-time.After(30 * time.Millisecond):
				}
				close(release)
				sqltest.Require(t, <-startDone)
				sqltest.Require(t, <-cancelDone)
			}
			err = s.StartProcess(ctx, work, owner, call, func(context.Context) error { launched.Add(1); return nil })
			if err == nil {
				t.Fatal("revoked/stale process started")
			}
			expected := int32(0)
			if first == "launch" {
				expected = 1
			}
			if launched.Load() != expected {
				t.Fatal("start invoked unexpectedly")
			}
			requests, err := s.ProcessStops(ctx)
			sqltest.Require(t, err)
			if first == "cancel" || first == "launch" || first == "revoke" {
				if len(requests) != 1 || requests[0].Owner != owner {
					t.Fatal("stop obligation lost")
				}
			}
		})
	}
}

type stoppingHost struct {
	recoveryHost
	kills    int
	failKill bool
}

func (h *stoppingHost) Kill(_ context.Context, owner hostport.Owner, _ string) (execcontract.Result, error) {
	h.kills++
	if h.failKill {
		return execcontract.Result{}, context.DeadlineExceeded
	}
	r := h.outcomes[owner]
	r.Status = "failed"
	r.FailureKind = "killed"
	h.outcomes[owner] = r
	return r, nil
}

func TestProcessStopRetriesAndRetiredScopes(t *testing.T) {
	for _, mode := range []string{"cancel", "revoke", "delete", "missing", "retry"} {
		t.Run(mode, func(t *testing.T) {
			s, ctx := sqltest.Database(t)
			_, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "primary"})
			sqltest.Require(t, err)
			side, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "owner", Kind: chatdata.SessionSideChat})
			sqltest.Require(t, err)
			work, owner, _ := admittedProcessFixture(t, s, side.ID)
			host := &stoppingHost{recoveryHost: recoveryHost{outcomes: map[hostport.Owner]execcontract.Result{}, acks: map[hostport.Owner]bool{}}}
			{
				r := completionFor(owner).Result
				r.Status = "running"
				host.outcomes[owner] = r
			}
			foreign := hostport.Owner{SessionID: side.ID, AgentID: "work:unrelated", ActionID: "foreign"}
			r := completionFor(foreign).Result
			r.Status = "running"
			host.outcomes[foreign] = r
			// Synthetic host Deliver only sends terminal outcomes, as the real host does.
			coordinator, err := processrun.Open(ctx, host, s)
			// For the missing-intent scenario Open has already settled its result;
			// create revocation afterward to prove a missing host is confirmable too.
			sqltest.Require(t, err)
			if mode == "missing" {
				delete(host.outcomes, owner)
			}
			if mode == "revoke" {
				sqltest.Require(t, s.RevokeProcess(ctx, owner))
			} else {
				sqltest.Require(t, s.CancelWork(ctx, work.ID))
			}
			if mode == "delete" {
				sqltest.Require(t, s.DeleteSession(ctx, side.ID))
			}
			host.failKill = mode == "retry"
			err = coordinator.StopRevoked(ctx)
			if mode == "retry" {
				if !errors.Is(err, context.DeadlineExceeded) {
					t.Fatal("lost kill failure")
				}
				pending, e := s.ProcessStops(ctx)
				sqltest.Require(t, e)
				if len(pending) != 1 {
					t.Fatal("failed kill was acknowledged")
				}
				host.failKill = false
				sqltest.Require(t, coordinator.StopRevoked(ctx))
			} else {
				sqltest.Require(t, err)
			}
			pending, err := s.ProcessStops(ctx)
			sqltest.Require(t, err)
			if len(pending) != 0 {
				t.Fatal("stop did not settle")
			}
			if host.outcomes[foreign].Status != "running" {
				t.Fatal("killed another agent")
			}
			if mode != "missing" && host.outcomes[owner].Status != "failed" {
				t.Fatal("owned process survived")
			}
			if mode == "revoke" {
				results, err := s.ProcessResults(ctx, work, 0)
				sqltest.Require(t, err)
				if len(results) != 1 || results[0].Result.FailureKind != "killed" {
					t.Fatal("revocation not returned to live owner")
				}
			}
		})
	}
}

func TestExecPermissionRevokesReservedActionAndRedactsResult(t *testing.T) {
	s, ctx := sqltest.Database(t)
	session, err := s.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	w, owner, call := admittedProcessFixture(t, s, session.ID)
	inv, err := s.PermissionInventory(ctx, permissions.Exec)
	sqltest.Require(t, err)
	sqltest.Require(t, s.SetExecPermission(ctx, permissions.RuleChange{Revision: inv.Revision, Mode: permissions.Deny}))
	sqltest.Require(t, s.SetExecPermission(ctx, permissions.RuleChange{Revision: inv.Revision + 1, Mode: permissions.Ask}))
	if err = s.StartProcess(ctx, w, owner, call, func(context.Context) error { t.Fatal("revoked launch"); return nil }); err == nil {
		t.Fatal("withdrawn grant reused")
	}
	c := completionFor(owner)
	c.Result.Stdout = "withheld fixture"
	sqltest.Require(t, s.CommitProcessModelReply(ctx, c))
	sqltest.Require(t, s.ReceiveProcessCompletion(ctx, c))
	got, ok, err := s.ProcessModelReply(ctx, w, call)
	sqltest.Require(t, err)
	if !ok || strings.Contains(got, "withheld") || !strings.Contains(got, "authority_revoked") {
		t.Fatal(got)
	}
}
