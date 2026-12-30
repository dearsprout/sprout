package integration_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	sqlite "github.com/dearsprout/sprout/internal/adapters/sqlite"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/bootstrap/policies"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/job"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func deliveryTurnFixture(t *testing.T) (*sqlite.Store, context.Context, workdata.Work, string) {
	t.Helper()
	s, ctx, w, p := proactiveFixture(t)
	sqltest.Require(t, s.FinishProactivity(ctx, w, p, proactiveOffer(p), proactivitydata.Selection{Keys: []string{"study:compare"}, Reason: "useful"}))
	var key string
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT delivery_id FROM proactivity_opportunities`).Scan(&key))
	return s, ctx, w, key
}

func TestDeliveryTurnCannotBypassReviewerAndCommitsOnce(t *testing.T) {
	s, ctx, w, key := deliveryTurnFixture(t)
	sqltest.Require(t, s.Tick(ctx, time.Now()))
	sqltest.Require(t, s.DispatchConnectorResearch(ctx, time.Now()))
	sqltest.Require(t, s.DispatchProactiveDelivery(ctx, time.Now()))
	messages, err := s.Messages(ctx, w.SessionID, 100)
	sqltest.Require(t, err)
	if len(messages) != 1 {
		t.Fatal("unreviewed draft delivered")
	}
	calls := 0
	s.SetProactiveDeliveryReviewer(func(_ context.Context, p proactivitydata.DeliveryPacket) (proactivitydata.DeliveryDecision, error) {
		calls++
		if p.Key != key || p.Draft == "" {
			t.Fatal("wrong candidate")
		}
		return proactivitydata.DeliveryDecision{Send: true, Text: "The comparison of the two plans is ready."}, nil
	})
	sqltest.Require(t, s.DispatchProactiveDelivery(ctx, time.Now()))
	sqltest.Require(t, s.DispatchProactiveDelivery(ctx, time.Now()))
	sqltest.Require(t, s.Tick(ctx, time.Now()))
	messages, err = s.Messages(ctx, w.SessionID, 100)
	sqltest.Require(t, err)
	if calls != 1 || len(messages) != 2 || messages[1].Text != "The comparison of the two plans is ready." {
		t.Fatal("rewrite or once-only delivery failed", calls, len(messages))
	}
	var status, actual string
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT status,actual_delivered_text FROM proactivity_opportunities`).Scan(&status, &actual))
	if status != "delivered" || actual != messages[1].Text {
		t.Fatal("ledger not actual delivered text")
	}
}

func TestDeliveryTurnCurrentConversationCanSuppressOldOffer(t *testing.T) {
	s, ctx, w, _ := deliveryTurnFixture(t)
	proactiveMessage(t, s, w.SessionID, "Already done. Please do not remind me.", time.Now())
	calls := 0
	s.SetProactiveDeliveryReviewer(func(_ context.Context, p proactivitydata.DeliveryPacket) (proactivitydata.DeliveryDecision, error) {
		calls++
		found := false
		for _, m := range p.Context.Messages {
			found = found || strings.Contains(m.Text, "Already done")
		}
		if !found {
			t.Fatal("delivery ignored current conversation")
		}
		return proactivitydata.DeliveryDecision{}, nil
	})
	sqltest.Require(t, s.DispatchProactiveDelivery(ctx, time.Now()))
	var status string
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT status FROM proactivity_opportunities`).Scan(&status))
	if status != "suppressed" || calls != 1 {
		t.Fatal(status, calls)
	}
	messages, err := s.Messages(ctx, w.SessionID, 100)
	sqltest.Require(t, err)
	if len(messages) != 2 {
		t.Fatal("suppressed outcome sent")
	}
}

func TestDeliveryTurnLateReplyAndEpochCannotCommit(t *testing.T) {
	for _, change := range []string{"message", "epoch"} {
		t.Run(change, func(t *testing.T) {
			s, ctx, w, _ := deliveryTurnFixture(t)
			s.SetProactiveDeliveryReviewer(func(_ context.Context, p proactivitydata.DeliveryPacket) (proactivitydata.DeliveryDecision, error) {
				if change == "message" {
					proactiveMessage(t, s, w.SessionID, "Handled meanwhile.", time.Now())
				} else {
					sqltest.Require(t, s.SetSettings(ctx, w.SessionID, workdata.Settings{Followups: false, TimeZone: "UTC"}))
					sqltest.Require(t, s.SetSettings(ctx, w.SessionID, workdata.Settings{Followups: true, TimeZone: "UTC"}))
				}
				return proactivitydata.DeliveryDecision{Send: true, Text: p.Draft}, nil
			})
			sqltest.Require(t, s.DispatchProactiveDelivery(ctx, time.Now()))
			var status string
			sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT status FROM proactivity_opportunities`).Scan(&status))
			if status != "stale" {
				t.Fatal("late reply sent", status)
			}
		})
	}
}

func TestDeliveryTurnLeaseAndDecisionRecoverWithoutRewriting(t *testing.T) {
	s, ctx, w, key := deliveryTurnFixture(t)
	p, decision, err := s.ClaimProactiveDelivery(ctx, time.Now())
	sqltest.Require(t, err)
	if p.Key != key || decision != nil {
		t.Fatal("claim missing")
	}
	next, _, err := s.ClaimProactiveDelivery(ctx, time.Now())
	sqltest.Require(t, err)
	if next.Key != "" {
		t.Fatal("second worker stole live turn")
	}
	raw, _ := json.Marshal(proactivitydata.DeliveryDecision{Send: true, Text: "The comparison is ready."})
	_, err = s.Pool.ExecContext(ctx, `UPDATE proactivity_delivery_turns SET decision_json=?2,status='reviewed',lease_expires_at=(strftime('%Y-%m-%d %H:%M:%f', 'now', '-1 second') || '000000+00:00') WHERE delivery_id=?1`, key, string(raw))
	sqltest.Require(t, err)
	reopened, err := sqlite.Open(ctx, os.Getenv("SPROUT_TEST_DATABASE_PATH"), policies.New())
	sqltest.Require(t, err)
	defer reopened.Close()
	calls := 0
	reopened.SetProactiveDeliveryReviewer(func(context.Context, proactivitydata.DeliveryPacket) (proactivitydata.DeliveryDecision, error) {
		calls++
		return proactivitydata.DeliveryDecision{}, errors.New("must not rewrite")
	})
	sqltest.Require(t, reopened.DispatchProactiveDelivery(ctx, time.Now()))
	if calls != 0 {
		t.Fatal("saved decision reran model")
	}
	messages, err := s.Messages(ctx, w.SessionID, 100)
	sqltest.Require(t, err)
	if len(messages) != 2 {
		t.Fatal("decision not recovered")
	}
}

func TestDeliveryTurnTransientFailureIsBoundedAndNoFallbackDraft(t *testing.T) {
	s, ctx, w, key := deliveryTurnFixture(t)
	calls := 0
	s.SetProactiveDeliveryReviewer(func(context.Context, proactivitydata.DeliveryPacket) (proactivitydata.DeliveryDecision, error) {
		calls++
		return proactivitydata.DeliveryDecision{}, errors.New("model unavailable")
	})
	for i := 0; i < 3; i++ {
		if s.DispatchProactiveDelivery(ctx, time.Now().Add(time.Minute)) == nil {
			t.Fatal("provider failure swallowed")
		}
	}
	sqltest.Require(t, s.DispatchProactiveDelivery(ctx, time.Now().Add(time.Minute)))
	messages, err := s.Messages(ctx, w.SessionID, 100)
	sqltest.Require(t, err)
	if len(messages) != 1 || calls != 3 {
		t.Fatal("fallback or unbounded retries", calls)
	}
	var status string
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT status FROM proactivity_delivery_turns WHERE delivery_id=?1`, key).Scan(&status))
	if status != "failed" {
		t.Fatal(status)
	}
}

func TestDeliveryTurnNetworkOutsideWriterAndSharedBackgroundSlot(t *testing.T) {
	s, ctx, w, _ := deliveryTurnFixture(t)
	entered, release := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	s.SetProactiveDeliveryReviewer(func(context.Context, proactivitydata.DeliveryPacket) (proactivitydata.DeliveryDecision, error) {
		calls.Add(1)
		close(entered)
		<-release
		return proactivitydata.DeliveryDecision{}, nil
	})
	done := make(chan error, 1)
	go func() { done <- s.DispatchProactiveDelivery(ctx, time.Now()) }()
	<-entered
	writeCtx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	sqltest.Require(t, s.Write(writeCtx, func(tx *common.Tx) error { _, err := tx.ExecContext(writeCtx, `SELECT 1`); return err }))
	sqltest.Require(t, s.DispatchProactiveDelivery(ctx, time.Now()))
	if calls.Load() != 1 {
		t.Fatal("concurrent background reviewer")
	}
	close(release)
	sqltest.Require(t, <-done)
	_, err := s.Messages(ctx, w.SessionID, 100)
	sqltest.Require(t, err)
}

func TestDeliveryTurnQuietAndFutureDeliveryDoNotRunModel(t *testing.T) {
	s, ctx, w, key := deliveryTurnFixture(t)
	calls := 0
	s.SetProactiveDeliveryReviewer(func(context.Context, proactivitydata.DeliveryPacket) (proactivitydata.DeliveryDecision, error) {
		calls++
		return proactivitydata.DeliveryDecision{}, nil
	})
	_, err := s.Pool.ExecContext(ctx, `UPDATE deliveries SET next_attempt_at=?2 WHERE delivery_id=?1`, key, common.TimeBind(time.Now().Add(time.Hour)))
	sqltest.Require(t, err)
	sqltest.Require(t, s.DispatchProactiveDelivery(ctx, time.Now()))
	if calls != 0 {
		t.Fatal("future delivery reviewed early")
	}
	_, err = s.Pool.ExecContext(ctx, `UPDATE deliveries SET next_attempt_at=?2 WHERE delivery_id=?1`, key, common.TimeBind(time.Now()))
	sqltest.Require(t, err)
	now := time.Now().UTC()
	from := now.Add(-time.Hour).Format("15:04")
	to := now.Add(time.Hour).Format("15:04")
	sqltest.Require(t, s.SetSettings(ctx, w.SessionID, workdata.Settings{Followups: true, TimeZone: "UTC", QuietFrom: from, QuietTo: to}))
	sqltest.Require(t, s.DispatchProactiveDelivery(ctx, time.Now()))
	if calls != 0 {
		t.Fatal("quiet turn invoked model")
	}
}

func TestDeliveryTurnConnectorRevokeBeforeAndAfterModel(t *testing.T) {
	for _, stage := range []string{"before", "after", "expiry"} {
		t.Run(stage, func(t *testing.T) {
			f := newConnectorPipelineFixture(t, false)
			f.proposal.Ideas = nil
			f.selection.IdeaKeys = nil
			f.finish(t)
			calls := 0
			f.s.SetProactiveDeliveryReviewer(func(_ context.Context, p proactivitydata.DeliveryPacket) (proactivitydata.DeliveryDecision, error) {
				calls++
				if stage == "after" {
					f.allowed.Store(false)
				}
				if stage == "expiry" {
					_, err := f.s.Pool.ExecContext(f.ctx, `UPDATE connector_research_sources SET expires_at=(strftime('%Y-%m-%d %H:%M:%f',observed_at,'+0.001 second') || '000000+00:00')`)
					sqltest.Require(t, err)
					time.Sleep(3 * time.Millisecond)
				}
				return proactivitydata.DeliveryDecision{Send: true, Text: p.Draft}, nil
			})
			if stage == "before" {
				f.allowed.Store(false)
			}
			err := f.s.DispatchProactiveDelivery(f.ctx, time.Now())
			if err == nil {
				t.Fatal("revoked source silently accepted")
			}
			if stage == "before" && calls != 0 || stage != "before" && calls != 1 || f.messages(t) != 0 {
				t.Fatal("revocation failed", calls, err)
			}
			var outbox string
			sqltest.Require(t, f.s.Pool.QueryRowContext(f.ctx, `SELECT status FROM deliveries WHERE delivery_id LIKE 'proactive:%'`).Scan(&outbox))
			if outbox != "expired" {
				t.Fatal("revocation remained deliverable", outbox)
			}
		})
	}
}

func TestDeliveryTurnLeaseBlocksBackgroundButNotForeground(t *testing.T) {
	s, ctx, w, _ := deliveryTurnFixture(t)
	_, _, err := s.ClaimProactiveDelivery(ctx, time.Now())
	sqltest.Require(t, err)
	proactiveMessage(t, s, w.SessionID, "A new fact for later research.", time.Now())
	_, err = s.Pool.ExecContext(ctx, `UPDATE proactivity_checks SET checked_at=(strftime('%Y-%m-%d %H:%M:%f', 'now', '-241 minutes') || '000000+00:00')`)
	sqltest.Require(t, err)
	sqltest.Require(t, s.TickProactivity(ctx, []string{"fixture"}))
	if _, err = s.Claim(ctx, "background", time.Minute); !errors.Is(err, job.ErrNoWork) {
		t.Fatal("delivery lease did not reserve background slot", err)
	}
	_, err = s.Submit(ctx, workdata.Submission{ID: recorderr.NewID(), SessionID: w.SessionID, Kind: "chat", Model: "fixture", Text: "Foreground remains usable."})
	sqltest.Require(t, err)
	front, err := s.Claim(ctx, "foreground", time.Minute)
	sqltest.Require(t, err)
	if front.Kind != "chat" {
		t.Fatal("foreground was blocked by delivery")
	}
}
