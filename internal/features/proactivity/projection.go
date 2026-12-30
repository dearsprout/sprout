package proactivity

import (
	"slices"
	"strings"

	data "github.com/dearsprout/sprout/internal/features/proactivity/contract"
)

// DeliveryModelInput never discloses leases, internal keys, source permissions or the
// capability research body. Current reader context is dated reference data.
func DeliveryModelInput(p data.DeliveryPacket) any {
	context := ModelPacket(p.Context)
	context.Capabilities, context.ConnectorDefinitions = nil, nil
	context.ConnectorSources, context.Research = nil, nil
	context.CapabilityResearch = nil
	return struct {
		EvidenceApps []data.AppCitation  `json:"evidenceApps,omitempty"`
		Draft        string              `json:"selectedDraft"`
		Current      data.Packet         `json:"currentConversation"`
		Sources      []data.PublicSource `json:"publicSources,omitempty"`
	}{p.EvidenceApps, p.Draft, context, modelSources(p.PublicSources)}
}

// ModelPacket is a projection, never the durable authorization/checkpoint
// record. Hidden history and host admission metadata are not model evidence.
func ModelPacket(p data.Packet) data.Packet {
	p = p.WithLocalEvidence()
	p.Research = forModel(p.Research)
	p.LocalResearch = nil
	p.IdeaMaintenance = nil
	p.Trigger = nil
	p.CheckDue, p.NewFacts = false, false
	p.MessageThrough = 0

	p.Signature, p.ResearchEpoch, p.Evaluation, p.ConnectorResolution = "", 0, nil, nil
	p.History = append([]data.Prior{}, p.History...)
	for i := len(p.History) - 1; i >= 0; i-- {
		if strings.HasPrefix(p.History[i].Key, "withheld:") {
			p.History = append(p.History[:i], p.History[i+1:]...)
		}
	}
	p.IdeaHistory = append([]data.IdeaHistory{}, p.IdeaHistory...)
	for i := len(p.IdeaHistory) - 1; i >= 0; i-- {
		if strings.HasPrefix(p.IdeaHistory[i].Key, "withheld:") {
			p.IdeaHistory = append(p.IdeaHistory[:i], p.IdeaHistory[i+1:]...)
		}
	}
	// Only expose votes for summaries already visible in this packet. Never
	// resurrect a withheld card via its feedback or include free-form reasons.
	if len(p.IdeaFeedback) > 0 {
		visible := make(map[string]string)
		for _, idea := range p.Ideas {
			if vote := p.IdeaFeedback[idea.ID]; vote != "" {
				visible[idea.ID] = vote
			}
		}
		for _, h := range p.IdeaHistory {
			if vote := p.IdeaFeedback[h.Summary.ID]; vote != "" {
				visible[h.Summary.ID] = vote
			}
		}
		p.IdeaFeedback = visible
	}
	return p
}

// The original page is private evidence for the delivery check. Subsequent
// decisions only need the inspected summary, URL, source ID and expiry.
func modelSources(sources []data.PublicSource) []data.PublicSource {
	out := slices.Clone(sources)
	for i := range out {
		out[i].Page = nil
	}
	return out
}

func forModel(r *data.Research) *data.Research {
	if r == nil {
		return nil
	}
	out := *r
	out.Topics = slices.Clone(r.Topics)
	for i := range out.Topics {
		out.Topics[i].Sources = modelSources(out.Topics[i].Sources)
	}
	return &out
}
