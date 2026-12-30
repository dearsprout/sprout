package permissions_test

import (
	"context"
	"testing"
	"time"

	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	security "github.com/dearsprout/sprout/internal/security/review"
	p "github.com/dearsprout/sprout/internal/security/review/permission"
)

func TestEgressHumanAllowIsOneRequestAndNeverSiteGrant(t *testing.T) {
	s, ctx := sqltest.Database(t)
	setLevel(t, s, ctx, p.LevelFull)
	room, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "egress"})
	sqltest.Require(t, err)
	w, err := s.Submit(ctx, workdata.Submission{SessionID: room.ID, Text: "search"})
	sqltest.Require(t, err)
	done := make(chan error, 1)
	go func() {
		done <- s.ReviewEgress(ctx, security.Scope{SessionID: room.ID, WorkID: w.ID}, security.OutboundInput{URL: "https://example.org/?q=secret"}, "model_error")
	}()
	var approval p.Approval
	until := time.Now().Add(3 * time.Second)
	for time.Now().Before(until) {
		list, err := s.Approvals(ctx, room.ID, "", 30)
		sqltest.Require(t, err)
		if len(list.Pending) > 0 {
			approval = list.Pending[0]
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if approval.ID == "" {
		t.Fatal("no pending egress review")
	}
	if len(approval.AllowedDecisions) != 2 || approval.Action != "security.network_egress" {
		t.Fatal(approval)
	}
	_, err = s.DecideApproval(ctx, approval.ID, p.Decision{SessionID: room.ID, Revision: approval.Revision, Decision: p.AllowAlways})
	if err == nil {
		t.Fatal("allowed persistent egress bypass")
	}
	_, err = s.DecideApproval(ctx, approval.ID, p.Decision{SessionID: room.ID, Revision: approval.Revision, Decision: p.AllowOnce})
	sqltest.Require(t, err)
	select {
	case err = <-done:
		sqltest.Require(t, err)
	case <-time.After(3 * time.Second):
		t.Fatal("request not resumed")
	}
	var n int
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT count(*) FROM permission_sites WHERE mode='allow'`).Scan(&n))
	if n != 0 {
		t.Fatal("egress created site grant")
	}
	got, err := s.GetApproval(ctx, room.ID, approval.ID)
	sqltest.Require(t, err)
	if got.Status != p.Consumed {
		t.Fatal(got.Status)
	}
	// A cancelled new request cannot consume or reuse the previous approval.
	cancelCtx, cancel := context.WithCancel(ctx)
	cancel()
	if s.ReviewEgress(cancelCtx, security.Scope{SessionID: room.ID, WorkID: w.ID}, security.OutboundInput{URL: "https://example.org/?q=other"}, "finding") == nil {
		t.Fatal("cancelled request allowed")
	}
}
