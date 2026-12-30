package integration_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"

	"sync"
	"testing"
	"time"

	inference "github.com/dearsprout/sprout/internal/adapters/model"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	goalsdata "github.com/dearsprout/sprout/internal/features/goals/contract"
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func r22Manifest(t *testing.T) (map[string]string, string) {
	t.Helper()
	files, _ := r21Manifest(t)
	for _, name := range []string{"build/qa/round-22/provider/pre-live-criteria.json", "build/qa/round-22/reference-source-evidence.json", "build/qa/round-21/provider/attempt-01/live_remaining.json"} {
		raw, err := os.ReadFile(filepath.Join("..", "..", "..", "..", name))
		sqltest.Require(t, err)
		files[name] = r19SHA(raw)
	}
	raw, err := json.Marshal(files)
	sqltest.Require(t, err)
	return files, r19SHA(raw)
}

func r22New(t *testing.T) *r19Lifecycle {
	t.Helper()
	t.Setenv("SPROUT_R19_QUALITY_OUTPUT", "")
	f := newR19Lifecycle(t, "background_summary")
	f.proof["boundary"] = "Initial immutable two-item card and original history are controlled bootstrap only. New partial/refusal observations run actual SQLite and all runtime research/preparation/selection/maintenance/delivery stages; model mode stated separately. No API-injected goal progress or prefilled remaining candidate."
	t.Cleanup(func() {
		f.proof["calls"], f.proof["checkpoints"], f.proof["failed"] = f.calls, f.checkpoints, t.Failed()
		r21Write(t, os.Getenv("SPROUT_R22_QUALITY_OUTPUT"), "result.json", f.proof)
	})
	return f
}

// Calibrate the same persisted lifecycle with explicit controlled replies;
// this server is never used by the live entry below.
func r22Controlled(t *testing.T, f *r19Lifecycle) *httptest.Server {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Messages []struct{ Role, Content string }
		}
		if sqltest.DecodeModelFixture(r.Body, &in) != nil || len(in.Messages) != 2 {
			http.Error(w, "invalid controlled request", 400)
			return
		}
		system, body := in.Messages[0].Content, in.Messages[1].Content
		stage, out, err := r21Reply(f, "remaining_immediate", system, body)
		f.mu.Lock()
		f.calls = append(f.calls, r19ProviderCall{stage, system, body, out})
		f.mu.Unlock()
		if err != nil {
			t.Error(err)
			http.Error(w, "unhandled controlled stage", 500)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"finish_reason": "stop", "message": map[string]string{"role": "assistant", "content": out}}}})
	}))
	t.Cleanup(s.Close)
	return s
}

func r22Exercise(t *testing.T, f *r19Lifecycle, config inference.Config) {
	t.Helper()
	original, err := f.s.IdeaDetail(f.ctx, f.cardID)
	sqltest.Require(t, err)
	beforeGoal, err := f.s.Goal(f.ctx, f.sid, f.goalID)
	sqltest.Require(t, err)
	f.proof["originalCard"], f.proof["originalGoal"] = original, beforeGoal
	f.observe(r19Partial)
	runtime, runErr := f.runAttempt(config)
	f.proof["partialRuntimeFailed"] = runErr != nil
	if runErr != nil {
		var reason string
		sqltest.Require(t, f.s.Pool.QueryRowContext(f.ctx, `SELECT COALESCE(terminal_reason,'') FROM work_items WHERE work_id=?1`, f.lastWorkID).Scan(&reason))
		f.proof["terminalReason"] = reason
		var snapshot json.RawMessage
		sqltest.Require(t, f.s.Pool.QueryRowContext(f.ctx, `SELECT json_object('workId',w.work_id,'state',w.status,'terminalReason',w.terminal_reason,'failedAttempts',e.failed_attempt_count,'checkpoint',e.checkpoint_json)
 FROM work_items w JOIN work_executions e USING(work_id) WHERE w.work_id=?1`, f.lastWorkID).Scan(common.JsonInto(&snapshot)))
		f.proof["failedRuntimeSnapshot"] = snapshot
		t.Fatal(runErr, reason)
	}
	current, err := f.s.IdeaDetail(f.ctx, f.cardID)
	sqltest.Require(t, err)
	f.proof["partialCard"], f.proof["originalCardUnchanged"] = current, reflect.DeepEqual(current, original)
	if !reflect.DeepEqual(current, original) {
		t.Fatal("partial observation changed original card promise")
	}
	goal, err := f.s.Goal(f.ctx, f.sid, f.goalID)
	sqltest.Require(t, err)
	f.proof["partialGoal"] = goal
	var maintenance []json.RawMessage
	rows, err := f.s.Pool.QueryContext(f.ctx, `SELECT decision_json FROM idea_reconciliations WHERE idea_id=?1 ORDER BY reconciliation_seq`, f.cardID)
	sqltest.Require(t, err)
	for rows.Next() {
		var raw json.RawMessage
		sqltest.Require(t, rows.Scan(common.JsonInto(&raw)))
		maintenance = append(maintenance, raw)
	}
	sqltest.Require(t, rows.Err())
	rows.Close()
	f.proof["partialMaintenance"] = maintenance
	if goal.Status != goalsdata.Active || goal.Revision != beforeGoal.Revision+1 || len(maintenance) != 1 {
		t.Error("partial progress and original card maintenance not actually applied once")
	} else {
		var decision proactivitydata.IdeaMaintenanceDecision
		sqltest.Require(t, json.Unmarshal(maintenance[0], &decision))
		states := map[string]string{}
		for _, item := range decision.Items {
			states[item.ID] = item.State
		}
		if !decision.Retain || len(states) != 2 || states["price"] != "completed" || states["features"] != "remaining" {
			t.Error("partial maintenance did not preserve exact remaining work")
		}
	}
	r20Dispatch(t, f, runtime.Observer().ReviewProactiveDelivery)
	partial := r20Assistants(t, f.s, f.ctx, f.sid)
	f.proof["partialActualMessages"] = partial
	// A quiet result is retained as an observation, never redrawn. It cannot
	// satisfy the predeclared positive remaining-result requirement.
	if len(partial) != 1 {
		t.Errorf("remaining result not delivered exactly once: %d; retain original observation", len(partial))
	}
	r20Reopen(t, f, len(partial))
	f.proof["partialRestartObservationCounts"] = f.proof["restartObservationCounts"]

	// This is a distinct explicit user change, not another draw of partial work.
	f.observe(r19Refusal)
	_, runErr = f.runAttempt(config)
	f.proof["refusalRuntimeFailed"] = runErr != nil
	if runErr != nil {
		var reason string
		sqltest.Require(t, f.s.Pool.QueryRowContext(f.ctx, `SELECT COALESCE(terminal_reason,'') FROM work_items WHERE work_id=?1`, f.lastWorkID).Scan(&reason))
		f.proof["terminalReason"] = reason
		var snapshot json.RawMessage
		sqltest.Require(t, f.s.Pool.QueryRowContext(f.ctx, `SELECT json_object('workId',w.work_id,'state',w.status,'terminalReason',w.terminal_reason,'failedAttempts',e.failed_attempt_count,'checkpoint',e.checkpoint_json)
 FROM work_items w JOIN work_executions e USING(work_id) WHERE w.work_id=?1`, f.lastWorkID).Scan(common.JsonInto(&snapshot)))
		f.proof["failedRuntimeSnapshot"] = snapshot
		t.Fatal(runErr, reason)
	}
	f.s.SetProactiveDeliveryReviewer(func(context.Context, proactivitydata.DeliveryPacket) (proactivitydata.DeliveryDecision, error) {
		t.Error("explicit refusal left a deliverable opportunity")
		return proactivitydata.DeliveryDecision{}, nil
	})
	sqltest.Require(t, f.s.DispatchProactiveDelivery(f.ctx, time.Now().Add(5*time.Minute)))
	var pending int
	var standing json.RawMessage
	sqltest.Require(t, f.s.Pool.QueryRowContext(f.ctx, `SELECT
 (SELECT count(*) FROM proactivity_opportunities WHERE session_id=?1 AND status='pending')+
 (SELECT count(*) FROM deliveries WHERE payload_json->>'sessionId'=?1 AND status='pending')+
 (SELECT count(*) FROM proactivity_delivery_turns WHERE session_id=?1 AND status IN ('pending','reviewed'))`, f.sid).Scan(&pending))
	sqltest.Require(t, f.s.Pool.QueryRowContext(f.ctx, `SELECT COALESCE(json_group_array(json_object('key',p.opportunity_id,'state',p.status,'expiresAt',p.expires_at,'outboxState',d.status,'nextAttempt',d.next_attempt_at,'turnState',t.status)), '[]')
 FROM proactivity_opportunities p LEFT JOIN deliveries d USING(delivery_id)
 LEFT JOIN proactivity_delivery_turns t USING(delivery_id) WHERE p.session_id=?1`, f.sid).Scan(common.JsonInto(&standing)))
	f.proof["refusalDeliveryStanding"], f.proof["refusalPendingRecords"] = standing, pending
	if pending != 0 {
		t.Error("refusal left pending work beyond the tested five-minute dispatch window")
	}
	goal, err = f.s.Goal(f.ctx, f.sid, f.goalID)
	sqltest.Require(t, err)
	f.proof["refusalGoal"] = goal
	_, cardErr := f.s.IdeaDetail(f.ctx, f.cardID)
	f.proof["refusalCardUnavailable"] = errors.Is(cardErr, recorderr.ErrNotFound)
	if goal.Status != goalsdata.Archived || !errors.Is(cardErr, recorderr.ErrNotFound) {
		t.Error("explicit refusal did not update tracking/card standing")
	}
	if !reflect.DeepEqual(partial, r20Assistants(t, f.s, f.ctx, f.sid)) {
		t.Error("refusal repeated or changed an earlier message")
	}
	r20Reopen(t, f, len(partial))
}

func TestR22UpstreamDurableQualityControlled(t *testing.T) {
	f := r22New(t)
	f.proof["modelMode"] = "controlled"
	s := r22Controlled(t, f)
	r22Exercise(t, f, inference.Config{Endpoint: s.URL, Model: "gpt-6-astra"})
}

func TestR22QualityPredeclare(t *testing.T) {
	dir := os.Getenv("SPROUT_R22_PREDECLARE")
	if dir == "" {
		t.Skip("root-only source freeze; no network")
	}
	files, digest := r22Manifest(t)
	r21Write(t, dir, "predeclared.json", map[string]any{"sourceDigest": digest, "sourceFiles": files, "observations": []string{r19Partial, r19Refusal}, "liveCallsAllowed": 24, "attemptsAllowed": 1, "initialCardControlled": true, "upstreamCandidateControlled": false})
}

type r22BoundedTransport struct {
	mu      sync.Mutex
	capture *r19LiveTransport
}

func (r *r22BoundedTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.capture.count >= 24 {
		return nil, errors.New("R22 finite call bound reached; no further draws")
	}
	return r.capture.RoundTrip(req)
}

func TestR22LiveUpstreamQualityOnce(t *testing.T) {
	approved := os.Getenv("SPROUT_R22_LIVE_APPROVED")
	if approved == "" {
		t.Skip("root-only frozen single attempt; no network")
	}
	files, digest := r22Manifest(t)
	dir := os.Getenv("SPROUT_R22_QUALITY_OUTPUT")
	if approved != digest || !filepath.IsAbs(dir) || os.Getenv("SPROUT_PROACTIVE_LIVE_MODEL") != "gpt-6-astra" || os.Getenv("SPROUT_PROACTIVE_LIVE_URL") != "https://api.openai.com/v1/responses" || os.Getenv("SPROUT_PROACTIVE_LIVE_KEY") == "" {
		t.Fatal("frozen source, private output and exact existing provider configuration required")
	}
	r19PrivateDatabase(t)
	r21Write(t, dir, "live-attempt.json", map[string]any{"sourceDigest": digest, "sourceFiles": files, "attemptsAllowed": 1, "callsAllowed": 24})
	f := r22New(t)
	f.live = true
	f.proof["modelMode"], f.proof["sourceDigest"] = "real all stages after controlled bootstrap", digest
	original := http.DefaultTransport
	capture := &r19LiveTransport{base: original, f: f, dir: dir, seen: map[string]bool{}}
	http.DefaultTransport = &r22BoundedTransport{capture: capture}
	defer func() {
		http.DefaultTransport = original
		_, after := r22Manifest(t)
		f.proof["sourceUnchanged"], f.proof["providerCalls"] = digest == after, capture.count
		if digest != after {
			t.Error("source changed during observation")
		}
	}()
	r22Exercise(t, f, inference.Config{Endpoint: os.Getenv("SPROUT_PROACTIVE_LIVE_URL"), APIKey: os.Getenv("SPROUT_PROACTIVE_LIVE_KEY"), Model: "gpt-6-astra"})
}
