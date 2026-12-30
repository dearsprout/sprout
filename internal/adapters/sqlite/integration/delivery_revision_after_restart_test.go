package integration_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	inference "github.com/dearsprout/sprout/internal/adapters/model"
	sqlite "github.com/dearsprout/sprout/internal/adapters/sqlite"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/bootstrap/policies"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	connectorcontract "github.com/dearsprout/sprout/internal/capabilities/connector"
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
)

// Only the synthetic upstream permission changes; the local observation and
// authorization epoch remain intact. The real runtime must notice this before
// giving the protected draft to the second, independent model reader.
func TestR16DeliveryUpstreamRevokeBetweenModels(t *testing.T) {
	f := newConnectorPipelineFixture(t, false)
	f.proposal.Ideas = nil
	f.selection.IdeaKeys = nil
	f.finish(t)
	var modelCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			Messages []struct{ Role, Content string } `json:"messages"`
		}
		if err := sqltest.DecodeModelFixture(r.Body, &input); err != nil || len(input.Messages) != 2 {
			t.Errorf("malformed fixture model request: %v", err)
			http.Error(w, "bad fixture", http.StatusBadRequest)
			return
		}
		n := modelCalls.Add(1)
		answer := `{"approved":true}`
		if n == 1 {
			if !strings.Contains(input.Messages[1].Content, "private-fixture-draft") {
				t.Error("first model did not receive the protected selected draft")
			}
			f.allowed.Store(false)
			answer = `{"send":true,"text":"The calendar comparison is ready."}`
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{
			"finish_reason": "stop", "message": map[string]any{"role": "assistant", "content": answer},
		}}})
	}))
	defer server.Close()
	runtime := sqltest.NewRuntime(f.s, inference.Config{Endpoint: server.URL, Model: "fixture"}, nil, nil, nil, nil)
	f.s.SetProactiveDeliveryReviewer(runtime.Observer().ReviewProactiveDelivery)
	err := f.s.DispatchProactiveDelivery(f.ctx, time.Now())
	if !errors.Is(err, connectorcontract.ErrPermissionDenied) {
		t.Fatalf("upstream revoke not returned: %v", err)
	}
	if modelCalls.Load() != 1 || f.messages(t) != 0 {
		t.Fatalf("upstream revoke reached another reader or delivery: modelCalls=%d messages=%d", modelCalls.Load(), f.messages(t))
	}
	var outboxState string
	sqltest.Require(t, f.s.Pool.QueryRowContext(f.ctx, `SELECT status FROM deliveries WHERE delivery_id LIKE 'proactive:%'`).Scan(&outboxState))
	if outboxState != "expired" {
		t.Fatalf("revoked delivery remains queued: %s", outboxState)
	}
}

// A final rewrite is durable in the turn, but the pending outbox must keep the
// originally claimed payload until an actual delivery commits. Otherwise the
// next claim mistakes a legitimate quiet-hours deferral for payload tampering.
func TestR16DeliveryRewriteSurvivesQuietDeferral(t *testing.T) {
	for _, reopen := range []bool{false, true} {
		name := "same_store"
		if reopen {
			name = "reopened_store"
		}
		t.Run(name, func(t *testing.T) {
			s, ctx, w, key := deliveryTurnFixture(t)
			const finalText = "The comparison of the two plans is ready."
			var original []byte
			sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT payload_json FROM deliveries WHERE delivery_id=?1`, key).Scan(&original))
			calls := 0
			s.SetProactiveDeliveryReviewer(func(context.Context, proactivitydata.DeliveryPacket) (proactivitydata.DeliveryDecision, error) {
				calls++
				now := time.Now().UTC()
				// Quiet settings may change while the bounded model request is in
				// flight. The conversation, source epoch and selected facts do not.
				sqltest.Require(t, s.SetSettings(ctx, w.SessionID, workdata.Settings{
					Followups: true, TimeZone: "UTC",
					QuietFrom: now.Add(-time.Hour).Format("15:04"),
					QuietTo:   now.Add(time.Hour).Format("15:04"),
				}))
				return proactivitydata.DeliveryDecision{Send: true, Text: finalText}, nil
			})
			sqltest.Require(t, s.DispatchProactiveDelivery(ctx, time.Now()))
			var samePayload bool
			var outboxState, turnState string
			var saved proactivitydata.DeliveryDecision
			sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT d.payload_json=?2,d.status,t.status,t.decision_json
 FROM deliveries d JOIN proactivity_delivery_turns t USING(delivery_id)
 WHERE d.delivery_id=?1`, key, string(original)).Scan(&samePayload, &outboxState, &turnState, common.JsonInto(&saved)))
			if !samePayload {
				t.Error("quiet deferral replaced the original pending payload with final wording")
			}
			if outboxState != "pending" || turnState != "reviewed" || !saved.Send || saved.Text != finalText {
				t.Fatalf("deferral lost durable decision: outbox=%s turn=%s decision=%+v", outboxState, turnState, saved)
			}
			messages, err := s.Messages(ctx, w.SessionID, 100)
			sqltest.Require(t, err)
			if len(messages) != 1 {
				t.Fatalf("quiet hours sent a message: %d", len(messages))
			}

			active := s
			if reopen {
				s.Close()
				active, err = sqlite.Open(ctx, os.Getenv("SPROUT_TEST_DATABASE_PATH"), policies.New())
				sqltest.Require(t, err)
				defer active.Close()
			}
			active.SetProactiveDeliveryReviewer(func(context.Context, proactivitydata.DeliveryPacket) (proactivitydata.DeliveryDecision, error) {
				calls++
				t.Error("durable reviewed decision reran a model after deferral")
				return proactivitydata.DeliveryDecision{}, nil
			})
			// A further tick while still quiet must preserve both the candidate
			// and its reviewed wording without acquiring a new model turn.
			sqltest.Require(t, active.DispatchProactiveDelivery(ctx, time.Now().Add(2*time.Minute)))
			sqltest.Require(t, active.SetSettings(ctx, w.SessionID, workdata.Settings{Followups: true, TimeZone: "UTC"}))
			sqltest.Require(t, active.DispatchProactiveDelivery(ctx, time.Now().Add(4*time.Minute)))
			sqltest.Require(t, active.DispatchProactiveDelivery(ctx, time.Now().Add(5*time.Minute)))
			messages, err = active.Messages(ctx, w.SessionID, 100)
			sqltest.Require(t, err)
			var opportunityState string
			sqltest.Require(t, active.Pool.QueryRowContext(ctx, `SELECT status FROM proactivity_opportunities WHERE delivery_id=?1`, key).Scan(&opportunityState))
			if calls != 1 || len(messages) != 2 || messages[len(messages)-1].Text != finalText || opportunityState != "delivered" {
				t.Fatalf("deferred rewrite was not delivered exactly once: calls=%d messages=%d opportunity=%s", calls, len(messages), opportunityState)
			}
		})
	}
}
