package integration_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	ideasstore "github.com/dearsprout/sprout/internal/adapters/sqlite/ideas"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	"github.com/dearsprout/sprout/internal/features/ideas"
	ideasdata "github.com/dearsprout/sprout/internal/features/ideas/contract"
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	"github.com/dearsprout/sprout/internal/runtime/job"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

// Recreate 070 using only disposable, synthetic fixture rows. Compare every
// preexisting column, not the additive NULL keys introduced by 072.
func TestR16IndependentReinitializePreservesRowsAndReceipts(t *testing.T) {
	for _, kind := range []string{"markdown", ideas.StaticBuild, ideas.DynamicBuild} {
		t.Run(kind, func(t *testing.T) {
			s, _, id, input := sqltest.CompletionIdeaFixture(t, kind)
			ctx := t.Context()
			original, err := s.ExecuteIdea(ctx, id, input)
			sqltest.Require(t, err)
			original = sqltest.CompleteIdeaBuild(t, s, ctx, original)
			tables := []string{"idea_completion_receipts", "idea_executions", "session_resources", "artifacts", "apps", "app_publications", "messages", "session_events", "ideas", "proactivity_opportunities", "deliveries"}
			snapshot := func(table string) string { return string(sqltest.SnapshotRows(t, s, ctx, "SELECT * FROM "+table)) }
			before := map[string]string{}
			for _, table := range tables {
				before[table] = snapshot(table)
			}
			sqltest.Require(t, s.Migrate(ctx))
			sqltest.Require(t, s.Migrate(ctx))
			for _, table := range tables {
				if after := snapshot(table); after != before[table] {
					t.Fatalf("071/072 changed old values in %s", table)
				}
			}
			replay, err := s.ExecuteIdea(ctx, id, input)
			sqltest.Require(t, err)
			if !sqltest.SameCompletionExecution(original, replay) {
				t.Fatal("071/072 changed completed receipt replay")
			}
			for _, table := range tables {
				if after := snapshot(table); after != before[table] {
					t.Fatalf("old receipt replay rewrote %s", table)
				}
			}
		})
	}
}

// A process may return after its lease expires and another worker has already
// delivered the saved opportunity. Its late model reply cannot overwrite text.
func TestR16IndependentExpiredWorkerCannotOverwriteReplacementDelivery(t *testing.T) {
	s, ctx, w, key := deliveryTurnFixture(t)
	entered, release := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	s.SetProactiveDeliveryReviewer(func(context.Context, proactivitydata.DeliveryPacket) (proactivitydata.DeliveryDecision, error) {
		if calls.Add(1) == 1 {
			close(entered)
			<-release
			return proactivitydata.DeliveryDecision{Send: true, Text: "Late first worker result."}, nil
		}
		return proactivitydata.DeliveryDecision{Send: true, Text: "Replacement worker result."}, nil
	})
	first := make(chan error, 1)
	go func() { first <- s.DispatchProactiveDelivery(ctx, time.Now()) }()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("review did not start")
	}
	_, err := s.Pool.ExecContext(ctx, `UPDATE proactivity_delivery_turns SET lease_expires_at=(strftime('%Y-%m-%d %H:%M:%f', 'now', '-1 second') || '000000+00:00') WHERE delivery_id=?1`, key)
	if err != nil {
		close(release)
		t.Fatal(err)
	}
	secondErr := s.DispatchProactiveDelivery(ctx, time.Now())
	close(release)
	sqltest.Require(t, secondErr)
	firstErr := <-first
	if !errors.Is(firstErr, job.ErrLease) {
		t.Fatalf("old worker was not fenced: %v", firstErr)
	}
	sqltest.Require(t, s.DispatchProactiveDelivery(ctx, time.Now()))
	messages, err := s.Messages(ctx, w.SessionID, 100)
	sqltest.Require(t, err)
	if calls.Load() != 2 || len(messages) != 2 || messages[1].Text != "Replacement worker result." {
		t.Fatalf("late reply overwrote or duplicated committed output: calls=%d messages=%+v", calls.Load(), messages)
	}
	var actual, status string
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT actual_delivered_text,status FROM proactivity_opportunities WHERE delivery_id=?1`, key).Scan(&actual, &status))
	if status != "delivered" || actual != "Replacement worker result." {
		t.Fatal("outcome ledger diverged from delivered message")
	}
}

func TestR16IndependentOpportunityExpiresDuringModel(t *testing.T) {
	s, ctx, w, key := deliveryTurnFixture(t)
	_, err := s.Pool.ExecContext(ctx, `UPDATE proactivity_opportunities SET expires_at=?2 WHERE delivery_id=?1`, key, common.TimeBind(time.Now().Add(150*time.Millisecond)))
	sqltest.Require(t, err)
	s.SetProactiveDeliveryReviewer(func(context.Context, proactivitydata.DeliveryPacket) (proactivitydata.DeliveryDecision, error) {
		time.Sleep(180 * time.Millisecond)
		return proactivitydata.DeliveryDecision{Send: true, Text: "Expired result must not arrive."}, nil
	})
	sqltest.Require(t, s.DispatchProactiveDelivery(ctx, time.Now()))
	messages, err := s.Messages(ctx, w.SessionID, 100)
	sqltest.Require(t, err)
	if len(messages) != 1 {
		t.Fatal("late result crossed opportunity expiry")
	}
	var status string
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT status FROM deliveries WHERE delivery_id=?1`, key).Scan(&status))
	if status != "expired" {
		t.Fatalf("expired outcome stayed retryable: %s", status)
	}
}

func TestR16IndependentPartialActivationBindsOnlySelectedClaims(t *testing.T) {
	for _, kind := range []string{"markdown", ideas.StaticBuild} {
		t.Run(kind, func(t *testing.T) {
			s, ctx := sqltest.Database(t)
			owner, err := s.EnsurePrimarySession(ctx)
			sqltest.Require(t, err)
			p := sqltest.PersonalizedFixture()
			if kind == ideas.StaticBuild {
				p = sqltest.TypedIdeaFixture(t, kind)
			}
			contract, err := ideas.CompileReview(ctx, p)
			sqltest.Require(t, err)
			a := ideasdata.Assessment{Key: contract.Key, Digest: contract.Digest, Feasibility: 4, Personalization: 4, Novelty: 4, Value: 4, Craft: 4, Reason: "Independent synthetic read of both compiled outputs."}
			for _, target := range contract.Items {
				a.Bindings = append(a.Bindings, ideasdata.ReviewBinding{ItemID: target.ItemID, TargetDigest: target.Digest, Fulfilled: true, Quote: target.Content})
			}
			p.Review = &a
			sqltest.Require(t, s.Write(ctx, func(tx *common.Tx) error {
				return ideasstore.ApplyProactiveIdeas(ctx, tx, owner.ID, []ideasdata.Proposal{p}, time.Now())
			}))
			id := ideasstore.PersonalizedIdeaID(owner.ID, p.Key)
			input := ideasdata.ExecuteInput{SessionID: owner.ID, RequestID: recorderr.NewID(), Mode: ideasdata.SelectedItems, ItemIDs: []string{"checklist"}}
			result, err := s.ExecuteIdea(ctx, id, input)
			sqltest.Require(t, err)
			result = sqltest.CompleteIdeaBuild(t, s, ctx, result)
			var receipt ideasdata.IdeaCompletionReceipt
			var originalReceipt string
			sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT receipt_json,receipt_json FROM idea_completion_receipts WHERE execution_id=?1`, result.ID).Scan(common.JsonInto(&receipt), &originalReceipt))
			if receipt.AuthoringDigest != contract.Digest || len(receipt.SelectedClaims) != 1 || receipt.SelectedClaims[0].ItemID != "checklist" || len(receipt.SelectedItemIDs) != 1 || receipt.SelectedItemIDs[0] != "checklist" {
				t.Fatalf("completion proof included unselected claims: %+v", receipt)
			}
			expected := a.Bindings[1]
			if receipt.SelectedClaims[0] != expected {
				t.Fatal("selected claim lost its original output digest or quote")
			}
			var body string
			if kind == "markdown" {
				artifacts, err := s.Artifacts(ctx, result.App.ID)
				sqltest.Require(t, err)
				if len(artifacts) != 1 {
					t.Fatal("partial activation created unexpected artifacts")
				}
				_, content, err := s.ArtifactContent(ctx, result.App.ID, artifacts[0].ID, false)
				sqltest.Require(t, err)
				body = string(content)
				if !strings.Contains(body, "查看天气") || strings.Contains(body, "公园") {
					t.Fatal("actual Markdown output escaped selected item scope")
				}
			} else {
				page, err := s.StaticPage(ctx, result.App.ID, "")
				sqltest.Require(t, err)
				body = string(page.Files["index.html"])
				if !strings.Contains(body, "选择的卡片") || strings.Contains(body, "未选中的卡片") {
					t.Fatal("actual static page escaped selected item scope")
				}
			}
			wire, err := json.Marshal(result)
			sqltest.Require(t, err)
			if strings.Contains(string(wire), "selectedClaims") || strings.Contains(string(wire), contract.Digest) {
				t.Fatal("private semantic proof leaked into existing client execution contract")
			}
			replay, err := s.ExecuteIdea(ctx, id, input)
			sqltest.Require(t, err)
			if !sqltest.SameCompletionExecution(result, replay) {
				t.Fatal("partial result changed on idempotent replay")
			}
			var after string
			sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT receipt_json FROM idea_completion_receipts WHERE execution_id=?1`, result.ID).Scan(&after))
			if after != originalReceipt {
				t.Fatal("replay changed original semantic completion proof")
			}
		})
	}
}
