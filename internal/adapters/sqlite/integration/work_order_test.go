package integration_test

import (
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	work "github.com/dearsprout/sprout/internal/features/work/contract"
)

func TestClaimKindOrder(t *testing.T) {
	s, ctx := sqltest.Database(t)
	session, err := s.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	for _, kind := range []string{"goal_bookkeeping", "ideas", "proactivity", "feed_topic_plan", "feed", "onboarding_tour", "chat", "feed_wire"} {
		sqltest.Require(t, s.Write(ctx, func(tx *common.Tx) error {
			return transaction.Submit(ctx, tx, work.Submission{SessionID: session.ID, ID: kind, Kind: kind, Text: "fixture"}, new(work.Work))
		}))
	}
	_, err = s.Pool.ExecContext(ctx, "UPDATE work_items SET created_at='2026-01-01 00:00:00'")
	sqltest.Require(t, err)
	for _, want := range []string{"feed_wire", "chat", "onboarding_tour", "feed", "feed_topic_plan", "ideas", "proactivity", "goal_bookkeeping"} {
		got, err := s.Claim(ctx, "worker", time.Minute)
		sqltest.Require(t, err)
		t.Logf("claim %s background=%t unattended=%t", got.ID, got.Background, got.ApprovalSubject().Unattended)
		if got.ID != want {
			t.Fatalf("got %q want %q", got.ID, want)
		}
		sqltest.Require(t, s.CancelWork(ctx, got.ID))
	}
}

func TestUnknownWorkKindRejected(t *testing.T) {
	s, ctx := sqltest.Database(t)
	session, err := s.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	if _, err := s.Submit(ctx, work.Submission{SessionID: session.ID, Kind: "not_registered"}); err == nil {
		t.Fatal("accepted unregistered work")
	}
}
