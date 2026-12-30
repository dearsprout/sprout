package proactivity

import (
	ideasdata "github.com/dearsprout/sprout/internal/features/ideas/contract"
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"

	"testing"
	"time"
)

func TestMemoryEvidenceOnlySupportsIdeaRelevance(t *testing.T) {
	version := proactivitydata.Digest("memory")
	packet := proactivitydata.Packet{ObservedAt: time.Now(), UserContext: &proactivitydata.UserContext{Version: version, Memory: "I enjoy fiction.", Soul: "Prefer receipts."}}
	idea := ideasdata.Proposal{EvidenceContext: &ideasdata.ContextEvidence{Version: version, Quote: "enjoy fiction"}}
	if err := packet.Validate(proactivitydata.Proposal{Ideas: []ideasdata.Proposal{idea}}); err != nil {
		t.Fatal(err)
	}
	for _, change := range []func(*ideasdata.ContextEvidence){
		func(c *ideasdata.ContextEvidence) { c.Version = proactivitydata.Digest("other") },
		func(c *ideasdata.ContextEvidence) { c.Quote = "Prefer receipts" },
		func(c *ideasdata.ContextEvidence) { c.Quote = "invented" },
		func(c *ideasdata.ContextEvidence) { c.Quote = "" },
	} {
		copy := *idea.EvidenceContext
		change(&copy)
		forged := idea
		forged.EvidenceContext = &copy
		if packet.Validate(proactivitydata.Proposal{Ideas: []ideasdata.Proposal{forged}}) == nil {
			t.Fatal("forged memory accepted", copy)
		}
	}
	evidence := []proactivitydata.Citation{{MessageID: version, Quote: "enjoy fiction"}}
	if packet.CitationsValid(evidence) {
		t.Fatal("memory became message authority")
	}
	packet.UserContext.Unavailable = true
	if packet.Validate(proactivitydata.Proposal{Ideas: []ideasdata.Proposal{idea}}) == nil {
		t.Fatal("unavailable memory accepted")
	}
}
