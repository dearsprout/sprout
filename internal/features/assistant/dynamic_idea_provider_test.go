package assistant

import (
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"

	workdata "github.com/dearsprout/sprout/internal/features/work/contract"

	"encoding/json"
	inference "github.com/dearsprout/sprout/internal/adapters/model"

	"github.com/dearsprout/sprout/internal/features/ideas"

	"github.com/dearsprout/sprout/internal/features/proactivity/observer"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func round17DynamicConfig(t *testing.T) (string, string, string, string) {
	t.Helper()
	if os.Getenv("SPROUT_R17_DYNAMIC_LIVE") != "1" || os.Getenv("SPROUT_R17_AUTHORIZED") != "1" {
		t.Skip("explicit coordinating-agent live authorization required")
	}
	model, key, endpoint := os.Getenv("SPROUT_PROACTIVE_LIVE_MODEL"), os.Getenv("SPROUT_PROACTIVE_LIVE_KEY"), os.Getenv("SPROUT_PROACTIVE_LIVE_URL")
	if model != "gpt-6-astra" || key == "" || endpoint != "https://api.openai.com/v1/responses" {
		t.Fatal("expected isolated configured provider")
	}
	for _, k := range []string{"SPROUT_DATABASE_URL", "SPROUT_TEST_DATABASE_URL", "DATABASE_URL"} {
		if os.Getenv(k) != "" {
			t.Fatal("no database endpoint allowed")
		}
	}
	dir := os.Getenv("SPROUT_PROACTIVE_LIVE_OUTPUT")
	root, err := filepath.Abs("../../../build/qa/round-17/provider")
	if err != nil {
		t.Fatal(err)
	}
	if !filepath.IsAbs(dir) || filepath.Dir(filepath.Clean(dir)) != root {
		t.Fatal("dedicated R17 provider attempt directory required")
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	return model, key, endpoint, dir
}

func round17OriginalDynamicPacket(t *testing.T) proactivitydata.Packet {
	t.Helper()
	raw, err := os.ReadFile("../../../build/qa/round-16/provider/attempt-03/dynamic_idea.json")
	if err != nil {
		t.Fatal(err)
	}
	if round16SHA(raw) != "5b7e718e0add12e54a48cf44d25b9e00e684ba7678cdcd1f83b247b056d0ef9c" {
		t.Fatal("original model evidence changed")
	}
	var report struct {
		OriginalPacket proactivitydata.Packet `json:"originalPacket"`
	}
	if err := json.Unmarshal(raw, &report); err != nil {
		t.Fatal(err)
	}
	return report.OriginalPacket
}

func round17DynamicSnapshot(t *testing.T) map[string]string {
	t.Helper()
	result := round16SourceSnapshot(t)
	for _, name := range []string{"internal/features/ideas/contract.go", "internal/features/ideas/build.go", "internal/features/assistant/dynamic_idea_provider_test.go", "internal/features/assistant/pulse_quality_provider_test.go", "internal/features/apps/contract/bridge.js"} {
		raw, err := os.ReadFile(filepath.Join("../../..", name))
		if err != nil {
			t.Fatal(err)
		}
		result[name] = round16SHA(raw)
	}
	return result
}

func TestR17RealProviderDynamicIdea(t *testing.T) {
	model, key, endpoint, dir := round17DynamicConfig(t)
	round17Save(t, dir, "dynamic_idea.started.json", map[string]any{"startedAt": time.Now().UTC(), "reason": "Check the dynamic idea material contract against the same synthetic input"})
	before, start := round17DynamicSnapshot(t), time.Now()
	var calls []round15Call
	original := http.DefaultTransport
	http.DefaultTransport = round16Transport{original, &calls}
	defer func() { http.DefaultTransport = original }()
	p := round17OriginalDynamicPacket(t)
	s := &round15AdditionalStore{proactivePipelineStore: proactivePipelineStore{packet: p}}
	r := newTestRuntime(s, inference.Config{Endpoint: endpoint, APIKey: key, Model: model}, nil, nil, nil, nil)
	err := r.execute(t.Context(), workdata.Work{Submission: workdata.Submission{ID: "synthetic-r16-dynamic-work", SessionID: p.SessionID, Kind: proactivitydata.WorkKind, Model: model}})
	issues := round16AuditIdea(t, calls, s.finishedProposal)
	if err != nil || s.failure != "" || s.finishCalls != 1 {
		issues = append(issues, "pipeline did not finish")
	}
	if len(s.finishedProposal.Ideas) != 1 || len(s.finishedSelection.IdeaKeys) != 1 {
		issues = append(issues, "coverage missing: one naturally selected idea required")
	}
	if len(s.finishedProposal.Opportunities) != 0 {
		issues = append(issues, "unrequested chat output")
	}
	for _, idea := range s.finishedProposal.Ideas {
		if idea.Build == nil || idea.Build.Kind != ideas.DynamicBuild {
			issues = append(issues, "coverage missing: actual dynamic_page required")
		}
	}
	counts, hashes := round16Classify(calls)
	after := round17DynamicSnapshot(t)
	if !reflect.DeepEqual(before, after) {
		issues = append(issues, "source changed during live sample")
	}
	// Persist the actual final checkpoint packet, including host capability admission,
	// rather than reconstructing fields for the downstream private database test.
	var final observer.ProactiveCheckpoint
	if len(s.checkpoints) > 0 {
		_ = json.Unmarshal(s.checkpoints[len(s.checkpoints)-1], &final)
	}
	round17Save(t, dir, "dynamic_idea.json", map[string]any{"model": model, "packet": final.Packet, "originalPacket": p, "proposal": s.finishedProposal, "selection": s.finishedSelection, "calls": calls, "actualStages": counts, "inputSHA256": hashes, "checkpoints": s.checkpoints, "failureClass": s.failure, "issues": issues, "passed": len(issues) == 0, "seconds": time.Since(start).Seconds(), "sourceBefore": before, "sourceAfter": after, "boundary": "Single synthetic input; no generated card/build/check/assessment patched by the harness. Actual independent review may request one product-supported copy repair, captured separately. Fake durable store; empty public research is an injected snapshot and empty capability discovery is not a tested connector. Real private-DB execution is a separate evidence file."})
	for _, issue := range issues {
		t.Error(issue)
	}
}
