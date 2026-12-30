package assistant

import (
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"

	workdata "github.com/dearsprout/sprout/internal/features/work/contract"

	"encoding/json"
	inference "github.com/dearsprout/sprout/internal/adapters/model"

	"github.com/dearsprout/sprout/internal/features/ideas"

	"github.com/dearsprout/sprout/internal/features/proactivity/observer"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Opt-in, wholly synthetic personal context; never reads the user's documents.
func TestR12RealProviderPublicResearch(t *testing.T) {
	model := os.Getenv("SPROUT_PROACTIVE_LIVE_MODEL")
	if model == "" {
		t.Skip("explicit live provider required")
	}
	at := time.Now().UTC()
	packet := proactivitydata.Packet{SessionID: "synthetic-primary", Signature: "synthetic-signature", ObservedAt: at,
		Messages: []proactivitydata.Message{{ID: "synthetic-user", Role: "user", Text: "I am studying science communication. An interesting recent scientific discovery with an original source would help me make a short explanation. Please find one useful angle; no reminders or ongoing subscription.", At: at.Add(-5 * time.Minute)}}, Capabilities: ideas.Capabilities()}
	s := &proactivePipelineStore{packet: packet}
	r := newTestRuntime(s, inference.Config{Endpoint: os.Getenv("SPROUT_PROACTIVE_LIVE_URL"), APIKey: os.Getenv("SPROUT_PROACTIVE_LIVE_KEY"), Model: model}, nil, nil, nil, nil)
	w := workdata.Work{Submission: workdata.Submission{ID: "synthetic-public-research", SessionID: packet.SessionID, Kind: proactivitydata.WorkKind, Model: model}}
	start := time.Now()
	err := r.execute(t.Context(), w)
	// Only bounded classification and synthetic outputs are persisted. Provider
	// errors and account configuration are never included in the report.
	var cp observer.ProactiveCheckpoint
	if len(s.checkpoints) > 0 {
		_ = json.Unmarshal(s.checkpoints[len(s.checkpoints)-1], &cp)
	}
	report := struct {
		Model       string                       `json:"model"`
		Duration    float64                      `json:"durationSeconds"`
		Passed      bool                         `json:"passed"`
		FinishCount int                          `json:"finishCount"`
		Failure     string                       `json:"privateFailure,omitempty"`
		Checkpoint  observer.ProactiveCheckpoint `json:"checkpoint"`
	}{model, time.Since(start).Seconds(), err == nil && s.finishCalls == 1, s.finishCalls, s.failure, cp}
	if dir := os.Getenv("SPROUT_PROACTIVE_LIVE_OUTPUT"); dir != "" {
		if e := os.MkdirAll(dir, 0700); e != nil {
			t.Fatal(e)
		}
		raw, _ := json.MarshalIndent(report, "", "  ")
		if e := os.WriteFile(filepath.Join(dir, "public-research.json"), raw, 0600); e != nil {
			t.Fatal(e)
		}
	}
	if err != nil {
		t.Fatal("live pipeline returned an error; private report contains bounded stage evidence")
	}
	if s.finishCalls != 1 || cp.Packet.Research == nil || !cp.Packet.Research.Valid() {
		t.Fatal("pipeline did not complete with valid research")
	}
	found := 0
	for _, topic := range cp.Packet.Research.Topics {
		if topic.Status == "success" {
			found += len(topic.Sources)
		}
	}
	if found == 0 {
		t.Fatal("no real cited findings; do not claim live research verified")
	}
	t.Logf("synthetic pipeline: %d cited findings, %d checkpoints, %.1fs; opportunities=%d ideas=%d", found, len(s.checkpoints), report.Duration, len(s.finishedProposal.Opportunities), len(s.finishedProposal.Ideas))
}
