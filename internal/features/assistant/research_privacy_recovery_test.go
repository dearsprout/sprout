package assistant

import (
	"encoding/json"
	"github.com/dearsprout/sprout/internal/features/proactivity/observer"
	"os"
	"strings"
	"testing"
)

func TestR12IndependentRecordedProviderEvidence(t *testing.T) {
	path := os.Getenv("SPROUT_R12_PROVIDER_REPORT")
	if path == "" {
		t.Skip("set recorded synthetic provider report")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var report struct {
		Passed      bool                         `json:"passed"`
		FinishCount int                          `json:"finishCount"`
		Checkpoint  observer.ProactiveCheckpoint `json:"checkpoint"`
	}
	if err = json.Unmarshal(raw, &report); err != nil {
		t.Fatal(err)
	}
	cp := report.Checkpoint
	if !report.Passed || report.FinishCount != 1 || cp.Proposal == nil || cp.Selection == nil || cp.Packet.Research == nil || !cp.Packet.Research.Valid() {
		t.Fatal("recorded live report lacks completed grounded research")
	}
	if err = cp.Packet.Validate(*cp.Proposal); err != nil {
		t.Fatal("live source digest/query/version or private grounding invalid", err)
	}
	selected, err := cp.Proposal.Selected(*cp.Selection)
	if err != nil {
		t.Fatal(err)
	}
	if len(selected) != 1 {
		t.Fatal("recorded fixture did not select exactly one grounded opportunity")
	}
	at := cp.Packet.ObservedAt
	for _, topic := range cp.Packet.Research.Topics {
		if topic.FinishedAt.After(at) {
			at = topic.FinishedAt
		}
	}
	for _, opportunity := range selected {
		if len(opportunity.EvidenceSourceIDs) == 0 {
			t.Fatal("live claim has no explicit source ID")
		}
		sources, err := cp.Packet.Research.Sources(opportunity.EvidenceSourceIDs, at)
		if err != nil {
			t.Fatal(err)
		}
		for _, source := range sources {
			if !strings.Contains(opportunity.Text, source.URL) {
				t.Fatal("selected live claim omitted original citation", source.URL)
			}
		}
	}
	t.Log("recorded real-provider packet independently passed query/content digest, source ID, private evidence, expiry boundary and original URL checks; no new network call")
}
