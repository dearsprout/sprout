package proactivity

import (
	ideasdata "github.com/dearsprout/sprout/internal/features/ideas/contract"
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"

	"testing"
	"time"
)

// Independent acceptance: private relevance must not acquire message authority.
func TestR10IndependentMemoryCannotAuthorizeChatGoalsOrRetirement(t *testing.T) {
	version := proactivitydata.Digest("independent memory")
	p := proactivitydata.Packet{ObservedAt: time.Now(), UserContext: &proactivitydata.UserContext{Version: version, Memory: "I enjoy sketching landscapes."}}
	idea := ideasdata.Proposal{EvidenceContext: &ideasdata.ContextEvidence{Version: version, Quote: "sketching landscapes"}}
	if err := p.Validate(proactivitydata.Proposal{Ideas: []ideasdata.Proposal{idea}}); err != nil {
		t.Fatal(err)
	}
	evidence := []proactivitydata.Citation{{MessageID: "memory:" + version + ":0", Quote: "sketching landscapes"}}
	for name, candidate := range map[string]proactivitydata.Proposal{
		"chat":   {Opportunities: []proactivitydata.Opportunity{{Key: "memory-offer", Kind: "offer", Text: "Here is a sketching plan", Reason: "personal preference", Evidence: evidence, ExpiresAt: time.Now().Add(time.Hour)}}},
		"retire": {RetireIdeas: []proactivitydata.IdeaRetirement{{Key: "old-sketch", Evidence: evidence}}},
	} {
		t.Run(name, func(t *testing.T) {
			if p.Validate(candidate) == nil {
				t.Fatal("memory was accepted as current message authorization")
			}
		})
	}
	for name, reference := range map[string]ideasdata.ContextEvidence{
		"wrong-version": {Version: proactivitydata.Digest("other instance"), Quote: "sketching landscapes"},
		"wrong-quote":   {Version: version, Quote: "buy art supplies"},
		"empty-quote":   {Version: version},
	} {
		t.Run(name, func(t *testing.T) {
			forged := idea
			forged.EvidenceContext = &reference
			if p.Validate(proactivitydata.Proposal{Ideas: []ideasdata.Proposal{forged}}) == nil {
				t.Fatal("unverifiable memory provenance accepted")
			}
		})
	}
}
