package assistant

import (
	"context"
	ideasdata "github.com/dearsprout/sprout/internal/features/ideas/contract"
	ideaJob "github.com/dearsprout/sprout/internal/features/ideas/daily"
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	"github.com/dearsprout/sprout/internal/features/proactivity/observer"
	"strings"
	"testing"
)

// Simulate a written pulse checkpoint surviving process loss. Publication must
// still be gated by an editor, including malformed output and a later retry.
func TestR15IndependentPrivateBookkeepingNeverEntersModelWire(t *testing.T) {
	packet, proposal, selection, work := proactivePipelineFixture()

	packet.Signature = "HOST_ONLY_SIGNATURE_CANARY"
	packet.ResearchEpoch = 17
	packet.Evaluation = &proactivitydata.Evaluation{Core: "HOST_ONLY_EVALUATION_CANARY", Sources: []string{"HOST_ONLY_SOURCE_CANARY"}}
	packet.ConnectorResolution = &proactivitydata.ConnectorResolution{Version: 1, Denied: 1, ObservedSourceIDs: []string{"HOST_ONLY_OBSERVED_CANARY"}}
	packet.History = append(packet.History, proactivitydata.Prior{Key: "withheld:HOST_ONLY_HISTORY_CANARY", Text: "HOST_ONLY_WITHHELD_TEXT_CANARY", Reason: "HOST_ONLY_REASON_CANARY"})
	packet.IdeaHistory = append(packet.IdeaHistory, proactivitydata.IdeaHistory{Key: "withheld:HOST_ONLY_IDEA_CANARY", Summary: ideasdata.Summary{Title: "HOST_ONLY_IDEA_SUMMARY_CANARY"}})
	store := &proactivePipelineStore{packet: packet, paired: true}
	calls := 0
	runtime := readerContextRuntime(t, func(system, body string) string {
		if system != observer.ProactiveLocalQueryPrompt(t.Context()) && system != observer.ProactiveCapabilityQueryPrompt(t.Context()) && system != observer.ProactiveLocalUserPrompt(t.Context()) && system != observer.ProactiveLocalGoalPrompt(t.Context()) {
			calls++
		}
		for _, marker := range []string{"HOST_ONLY_", "connectorResolution", "researchEpoch", "evaluation", "withheld:"} {
			if strings.Contains(body, marker) {
				t.Errorf("private bookkeeping reached model: %s", marker)
			}
		}
		switch {
		case system == observer.ProactiveLocalQueryPrompt(t.Context()) || system == observer.ProactiveCapabilityQueryPrompt(t.Context()):
			return `{"queries":[]}`
		case system == observer.ProactiveLocalUserPrompt(t.Context()) || system == observer.ProactiveLocalGoalPrompt(t.Context()):
			return `{"findings":[]}`
		case strings.HasPrefix(system, observer.ProactivePreparePrompt(context.Background())), strings.HasPrefix(system, ideaJob.ProactiveIdeaPreparePrompt(t.Context())):
			return proactiveJSON(t, proposal)
		case system == ideaJob.ProactiveIdeaReviewPrompt(context.Background()):
			return legacyIdeaAssessmentResponse(t, body)
		case system == ideaJob.ProactiveDailySelectPrompt(context.Background()):
			return proactiveJSON(t, selection)
		}
		t.Error("unexpected model stage")
		return `{}`
	})
	runtime.store = store
	if err := runPair(t, runtime, store, work); err != nil {
		t.Fatal(err)
	}
	if calls != 4 || store.outputApplications != 1 {
		t.Fatalf("pipeline incomplete: calls=%d applied=%d", calls, store.outputApplications)
	}
	if len(store.checkpoints) == 0 || !strings.Contains(string(store.checkpoints[0]), "HOST_ONLY_OBSERVED_CANARY") {
		t.Fatal("private durable recovery data was removed instead of projected")
	}
}
