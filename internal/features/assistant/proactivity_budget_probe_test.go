package assistant

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	inference "github.com/dearsprout/sprout/internal/adapters/model"
	"github.com/dearsprout/sprout/internal/features/ideas"
	ideasdata "github.com/dearsprout/sprout/internal/features/ideas/contract"
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	"github.com/dearsprout/sprout/internal/features/proactivity/observer"
	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/agent/observation"
)

// Diagnostic only, using synthetic context and an explicit probe deadline.
func TestProactivitySyntheticPreparationBudgetProbe(t *testing.T) {
	model := os.Getenv("SPROUT_PROACTIVE_LIVE_MODEL")
	if model == "" {
		t.Skip("explicit provider diagnosis only")
	}
	memory := "我喜欢写短篇小说，开头容易卡住，希望有可反复使用的写作练习。不要催促或提醒。"
	p := proactivitydata.Packet{SessionID: "synthetic-primary", ObservedAt: time.Now().UTC(), Signature: "synthetic", Capabilities: ideas.Capabilities(), UserContext: &proactivitydata.UserContext{Version: proactivitydata.Digest(memory), Memory: memory}}
	raw, _ := json.Marshal(p)
	r := newTestRuntime(nil, inference.Config{Endpoint: os.Getenv("SPROUT_PROACTIVE_LIVE_URL"), APIKey: os.Getenv("SPROUT_PROACTIVE_LIVE_KEY"), Model: model}, nil, nil, nil, nil)
	ctx, cancel := context.WithTimeout(t.Context(), 120*time.Second)
	defer cancel()
	started := time.Now()
	reply, err := r.observe(ctx, "proactivity", observation.Task{Model: model, Prompt: observer.ProactivePreparePrompt(context.Background()) + "\n" + ideas.PreparationContract(context.Background()), Input: []runagent.Item{runagent.Text("user", string(raw))}})
	elapsed := time.Since(started)
	if err != nil {
		t.Fatalf("probe failed after %v: %s", elapsed, strings.ReplaceAll(err.Error(), os.Getenv("SPROUT_PROACTIVE_LIVE_KEY"), "[redacted]"))
	}
	var proposal proactivitydata.Proposal
	if err = json.Unmarshal([]byte(reply.Message.Text()), &proposal); err != nil {
		t.Fatal("invalid proposal JSON", err)
	}
	if err = p.Validate(proposal); err != nil {
		t.Fatal(err)
	}
	if err = ideas.ValidateProposals(proposal.Ideas); err != nil {
		t.Fatal(err)
	}
	for _, idea := range proposal.Ideas {
		if _, err = ideas.PrepareBuild(ctx, idea.Detail, idea.Sections, idea.Build, ideasdata.ExecuteInput{Mode: ideasdata.Full}); err != nil {
			t.Fatal(err)
		}
	}
	proof, _ := json.MarshalIndent(map[string]any{"elapsedSeconds": elapsed.Seconds(), "packet": p, "proposal": proposal, "diagnosticDeadlineSeconds": 120}, "", "  ")
	if dir := os.Getenv("SPROUT_PROACTIVE_LIVE_OUTPUT"); dir != "" {
		if err = os.WriteFile(filepath.Join(dir, "memory-budget-probe.json"), proof, 0600); err != nil {
			t.Fatal(err)
		}
	}
	t.Logf("prepared %d ideas in %.2fs", len(proposal.Ideas), elapsed.Seconds())
}
