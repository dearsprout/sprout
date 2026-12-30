package integration_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	inference "github.com/dearsprout/sprout/internal/adapters/model"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	goalsdata "github.com/dearsprout/sprout/internal/features/goals/contract"
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

// R21 is a NEW declared, derived sample: unchanged original user evidence,
// controlled selected preparation restricted to r20Answer's remaining feature
// facts. It never rewrites the broader R19/R20 candidate or its failed capture.
func r21Write(t *testing.T, dir, name string, value any) {
	t.Helper()
	if dir == "" {
		return
	}
	if !filepath.IsAbs(dir) {
		t.Fatal("R21 output must be an explicit absolute private directory")
	}
	sqltest.Require(t, os.MkdirAll(dir, 0700))
	sqltest.Require(t, os.Chmod(dir, 0700))
	raw, err := json.MarshalIndent(value, "", "  ")
	sqltest.Require(t, err)
	file, err := os.OpenFile(filepath.Join(dir, name), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	sqltest.Require(t, err)
	_, err = file.Write(raw)
	sqltest.Require(t, err)
	sqltest.Require(t, file.Close())
}

func r21Manifest(t *testing.T) (map[string]string, string) {
	t.Helper()
	manifest, _ := r20Manifest(t)
	const criteria = "build/qa/round-21/provider/pre-live-criteria.json"
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "..", criteria))
	sqltest.Require(t, err)
	manifest[criteria] = r19SHA(raw)
	const leads = "build/qa/round-20/provider/public-attempt-01/result.json"
	raw, err = os.ReadFile(filepath.Join("..", "..", "..", "..", leads))
	sqltest.Require(t, err)
	manifest[leads] = r19SHA(raw)
	raw, err = json.Marshal(manifest)
	sqltest.Require(t, err)
	return manifest, r19SHA(raw)
}

func r21Reply(f *r19Lifecycle, scenario, system, body string) (string, string, error) {
	stage, out, err := r20Reply(f, scenario, system, body)
	if err != nil {
		return stage, out, err
	}
	if f.step == 1 && stage == "prepare" {
		var proposal proactivitydata.Proposal
		if err := json.Unmarshal([]byte(out), &proposal); err != nil {
			return stage, "", err
		}
		for i := range proposal.Opportunities {
			proposal.Opportunities[i].Text = r20Answer
			proposal.Opportunities[i].Reason = "R21 predeclared derived preparation: only remaining offline export and collaboration facts; completed prices excluded."
		}
		raw, err := json.Marshal(proposal)
		return stage, string(raw), err
	}
	return stage, out, nil
}

func r21Server(t *testing.T, f *r19Lifecycle, scenario string) *httptest.Server {
	t.Helper()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			Messages []struct{ Role, Content string } `json:"messages"`
		}
		if sqltest.DecodeModelFixture(r.Body, &input) != nil || len(input.Messages) != 2 {
			http.Error(w, "bad controlled request", 400)
			return
		}
		system, body := input.Messages[0].Content, input.Messages[1].Content
		stage, out, err := r21Reply(f, scenario, system, body)
		f.mu.Lock()
		f.calls = append(f.calls, r19ProviderCall{stage, system, body, out})
		f.mu.Unlock()
		if err != nil {
			t.Error(err)
			http.Error(w, "unexpected stage", 500)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"finish_reason": "stop", "message": map[string]string{"role": "assistant", "content": out}}}})
	}))
	t.Cleanup(upstream.Close)
	return upstream
}

func r21Prepare(t *testing.T, scenario string) *r19Lifecycle {
	t.Helper()
	// Reused helpers must never write into historical capture directories.
	t.Setenv("SPROUT_R19_QUALITY_OUTPUT", "")
	t.Setenv("SPROUT_R20_QUALITY_OUTPUT", "")
	f := newR19Lifecycle(t, "api_summary")
	f.proof["boundary"] = "R21 new derived sample: original supplied user facts and actual SQLite lifecycle; controlled preparation/maintenance. Only root-approved final composition/review may be live."
	f.proof["originalUserMessage"], f.proof["currentUserMessage"], f.proof["selectedCandidate"] = r19Original, r19Partial, r20Answer
	f.proof["r19OriginalCaptureSHA256"] = r20OriginalCapture(t, false)
	f.proof["priorCandidatePreserved"] = r20Draft
	t.Cleanup(func() {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.proof["calls"], f.proof["checkpoints"], f.proof["failed"] = f.calls, f.checkpoints, t.Failed()
		f.proof["scenario"], f.proof["sessionId"], f.proof["cardId"] = scenario, f.sid, f.cardID
		r21Write(t, os.Getenv("SPROUT_R21_QUALITY_OUTPUT"), scenario+".json", f.proof)
	})
	text := r19Partial
	if scenario == "completed" {
		text = r20Completed
	}
	if scenario == "no_new_value" {
		text = r20NoValue
	}
	f.proof["currentUserMessage"] = text
	f.observe(text)
	if scenario != "completed" && scenario != "no_new_value" {
		g, err := f.s.Goal(f.ctx, f.sid, f.goalID)
		sqltest.Require(t, err)
		summary := "价格已完成，功能比较仍保留"
		_, err = f.s.UpdateGoal(f.ctx, f.sid, f.goalID, goalsdata.Change{Revision: g.Revision, Metadata: goalsdata.Metadata{Summary: &summary}})
		sqltest.Require(t, err)
	}
	upstream := r21Server(t, f, scenario)
	f.run(inference.Config{Endpoint: upstream.URL, Model: "gpt-6-astra"})
	if scenario != "completed" && scenario != "no_new_value" {
		var draft string
		var maintained int
		sqltest.Require(t, f.s.Pool.QueryRowContext(f.ctx, `SELECT draft FROM proactivity_opportunities WHERE session_id=?1 AND status='pending'`, f.sid).Scan(&draft))
		sqltest.Require(t, f.s.Pool.QueryRowContext(f.ctx, `SELECT count(*) FROM idea_reconciliations WHERE idea_id=?1`, f.cardID).Scan(&maintained))
		if draft != r20Answer || maintained != 1 {
			t.Fatal("remaining-only preparation/maintenance not committed", draft, maintained)
		}
		var decision proactivitydata.IdeaMaintenanceDecision
		sqltest.Require(t, f.s.Pool.QueryRowContext(f.ctx, `SELECT decision_json FROM idea_reconciliations WHERE idea_id=?1 ORDER BY reconciliation_seq DESC LIMIT 1`, f.cardID).Scan(common.JsonInto(&decision)))
		states := map[string]string{}
		for _, item := range decision.Items {
			states[item.ID] = item.State
		}
		if !decision.Retain || states["price"] != "completed" || states["features"] != "remaining" {
			t.Fatal("actual maintenance did not preserve only remaining scope", decision)
		}
		f.proof["maintenanceDecision"] = decision
		f.proof["persistedSelectedCandidate"], f.proof["maintenanceReceipts"] = draft, maintained
	}
	return f
}

func TestR21RemainingImmediateDelivery(t *testing.T) {
	f := r21Prepare(t, "remaining_immediate")
	before, err := f.s.IdeaDetail(f.ctx, f.cardID)
	sqltest.Require(t, err)
	upstream := r21Server(t, f, "remaining_immediate")
	runtime := sqltest.NewRuntime(f.s, inference.Config{Endpoint: upstream.URL, Model: "gpt-6-astra"}, nil, nil, nil, nil)
	r20Dispatch(t, f, runtime.Observer().ReviewProactiveDelivery)
	after, err := f.s.IdeaDetail(f.ctx, f.cardID)
	sqltest.Require(t, err)
	if !reflect.DeepEqual(before, after) {
		t.Fatal("delivery rewrote original card")
	}
	messages := r20Assistants(t, f.s, f.ctx, f.sid)
	if len(messages) != 1 || messages[0].Text != r20Answer {
		t.Fatal("remaining result not committed once")
	}
	r20Reopen(t, f, 1)
}

func TestR21RemainingNegativeStates(t *testing.T) {
	for _, scenario := range []string{"completed", "no_new_value", "queued_refusal"} {
		t.Run(scenario, func(t *testing.T) {
			f := r21Prepare(t, scenario)
			if scenario == "queued_refusal" {
				f.observe(r19Refusal)
				upstream := r21Server(t, f, scenario)
				f.run(inference.Config{Endpoint: upstream.URL, Model: "gpt-6-astra"})
			}
			r20Dispatch(t, f, func(context.Context, proactivitydata.DeliveryPacket) (proactivitydata.DeliveryDecision, error) {
				t.Error("negative entered final model")
				return proactivitydata.DeliveryDecision{}, nil
			})
			if len(r20Assistants(t, f.s, f.ctx, f.sid)) != 0 {
				t.Fatal("negative delivered chat")
			}
			g, err := f.s.Goal(f.ctx, f.sid, f.goalID)
			sqltest.Require(t, err)
			_, cardErr := f.s.IdeaDetail(f.ctx, f.cardID)
			if scenario == "no_new_value" {
				if cardErr != nil || g.Status != goalsdata.Active {
					t.Fatal("quiet discarded remaining work")
				}
			} else if !errors.Is(cardErr, recorderr.ErrNotFound) || scenario == "completed" && g.Status != goalsdata.Completed || scenario == "queued_refusal" && g.Status != goalsdata.Archived {
				t.Fatal("terminal intention not persisted", g.Status, cardErr)
			}
			f.proof["goal"] = g
			r20Reopen(t, f, 0)
		})
	}
}

func TestR21QualityPredeclare(t *testing.T) {
	dir := os.Getenv("SPROUT_R21_PREDECLARE")
	if dir == "" {
		t.Skip("root-only source freeze; no model")
	}
	manifest, digest := r21Manifest(t)
	r20OriginalCapture(t, true)
	r21Write(t, dir, "predeclared.json", map[string]any{"sourceDigest": digest, "sourceFiles": manifest, "candidateText": r20Answer, "priorCandidateUnchanged": r20Draft, "currentUserMessage": r19Partial, "liveCallsAllowed": 2, "boundary": "New derived controlled remaining-only preparation; real private PG. Only final compose/review may use a real model. Suppression retained, no reroll."})
	t.Log("R21 frozen source digest", digest)
}

func TestR21LiveRemainingOnce(t *testing.T) {
	approval := os.Getenv("SPROUT_R21_LIVE_APPROVED")
	if approval == "" {
		t.Skip("root frozen-source approval required; no real model")
	}
	manifest, digest := r21Manifest(t)
	if approval != digest {
		t.Fatal("source changed since root freeze")
	}
	r19PrivateDatabase(t)
	dir := os.Getenv("SPROUT_R21_QUALITY_OUTPUT")
	if !filepath.IsAbs(dir) || os.Getenv("SPROUT_PROACTIVE_LIVE_MODEL") != "gpt-6-astra" || os.Getenv("SPROUT_PROACTIVE_LIVE_URL") != "https://api.openai.com/v1/responses" || os.Getenv("SPROUT_PROACTIVE_LIVE_KEY") == "" {
		t.Fatal("explicit private output and approved provider required")
	}
	r21Write(t, dir, "live-attempt.json", map[string]any{"sourceDigest": digest, "callsAllowed": 2})
	f := r21Prepare(t, "live_remaining")
	f.proof["sourceDigest"], f.proof["sourceFiles"] = digest, manifest
	f.proof["boundary"] = "Real final compose/review only; remaining-only candidate is controlled R21 derived sample, not an edited R20 provider result. Original card and maintenance use real private PG; no real model authorship claim for preparation."
	original := http.DefaultTransport
	capture := &r19LiveTransport{base: original, f: f, dir: dir, seen: map[string]bool{}}
	http.DefaultTransport = &r20FinalTransport{capture: capture}
	defer func() { http.DefaultTransport = original }()
	t.Cleanup(func() { f.proof["realProviderCalls"] = capture.count })
	runtime := sqltest.NewRuntime(f.s, inference.Config{Endpoint: os.Getenv("SPROUT_PROACTIVE_LIVE_URL"), APIKey: os.Getenv("SPROUT_PROACTIVE_LIVE_KEY"), Model: "gpt-6-astra"}, nil, nil, nil, nil)
	// No live retry path: capture closes on any failure. Persist actual state even
	// if dispatch fails before its normal result capture.
	defer func() { f.proof["actualAssistantMessages"] = r20Assistants(t, f.s, f.ctx, f.sid) }()
	r20Dispatch(t, f, runtime.Observer().ReviewProactiveDelivery)
	messages := r20Assistants(t, f.s, f.ctx, f.sid)
	if len(messages) > 1 {
		t.Fatal("live output duplicated")
	}
	f.proof["semanticReview"] = "Independent semantic review required; zero/suppressed output is retained without another draw. No keyword heuristic declares quality."
	r20Reopen(t, f, len(messages))
	_, after := r21Manifest(t)
	f.proof["sourceUnchanged"] = after == digest
	if after != digest {
		t.Fatal("source changed during single live observation")
	}
	t.Log(fmt.Sprintf("R21 final calls=%d actual messages=%d; independent semantic review pending", capture.count, len(messages)))
}
