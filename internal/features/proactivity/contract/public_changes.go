package contract

import (
	"slices"

	ideasdata "github.com/dearsprout/sprout/internal/features/ideas/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

// PublicChanges identifies the exact immutable sources rejected by a live
// read. Callers without a checkpoint to reduce must still fail closed.
type PublicChanges map[string]string

func (PublicChanges) Error() string { return "public evidence unavailable" }
func (PublicChanges) Unwrap() error { return recorderr.ErrConflict }

func (bad PublicChanges) Affects(ids []string) bool {
	return slices.ContainsFunc(ids, func(id string) bool { return bad[id] != "" })
}

// Remove invalidates the whole candidate, never just its citation. Clone
// before filtering so a failed transaction cannot mutate its caller's packet.
func (bad PublicChanges) Remove(p *Packet, proposal *Proposal, selection *Selection) bool {
	if len(bad) == 0 || p.Research == nil {
		return false
	}
	research := *p.Research
	research.Topics = slices.Clone(research.Topics)
	removed := false
	for i := range research.Topics {
		t := &research.Topics[i]
		sources := slices.DeleteFunc(slices.Clone(t.Sources), func(s PublicSource) bool { return bad[s.ID] != "" })
		if len(sources) == len(t.Sources) {
			continue
		}
		removed = true
		t.Sources = sources
		if len(sources) == 0 {
			t.Status, t.Reason = "unavailable", "public_evidence_unavailable"
		}
	}
	if !removed {
		return false
	}
	p.Research = &research
	if proposal == nil {
		return true
	}
	lostOffers, lostIdeas := map[string]bool{}, map[string]bool{}
	proposal.Opportunities = slices.DeleteFunc(slices.Clone(proposal.Opportunities), func(o Opportunity) bool {
		lostOffers[o.Key] = bad.Affects(o.EvidenceSourceIDs)
		return lostOffers[o.Key]
	})
	proposal.Ideas = slices.DeleteFunc(slices.Clone(proposal.Ideas), func(i ideasdata.Proposal) bool {
		lostIdeas[i.Key] = bad.Affects(i.EvidenceSourceIDs)
		return lostIdeas[i.Key]
	})
	if selection != nil {
		selection.Keys = slices.DeleteFunc(slices.Clone(selection.Keys), func(k string) bool { return lostOffers[k] })
		selection.IdeaKeys = slices.DeleteFunc(slices.Clone(selection.IdeaKeys), func(k string) bool { return lostIdeas[k] })
	}
	return true
}
