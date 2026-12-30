package contract

import (
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	"time"
)

func (p Packet) ConnectorEvidence(ids []string, at time.Time) ([]ConnectorSource, error) {
	if len(ids) > 4 {
		return nil, recorderr.ErrInvalid
	}
	result := []ConnectorSource{}
	seen := map[string]bool{}
	for _, id := range ids {
		if seen[id] {
			return nil, recorderr.ErrInvalid
		}
		seen[id] = true
		found := false
		for _, source := range p.ConnectorSources {
			if source.ID == id && source.SessionID == p.SessionID && source.Valid(at) {
				result = append(result, source)
				found = true
				break
			}
		}
		if !found {
			return nil, recorderr.ErrInvalid
		}
	}
	return result, nil
}

func (p Packet) ConnectorEvidenceCurrent(v Proposal, at time.Time) bool {
	for _, o := range v.Opportunities {
		sources, err := p.ConnectorEvidence(o.EvidenceConnectorIDs, at)
		if err != nil {
			return false
		}
		for _, source := range sources {
			if o.ExpiresAt.After(source.ExpiresAt) {
				return false
			}
		}
	}
	for _, idea := range v.Ideas {
		if _, err := p.ConnectorEvidence(idea.EvidenceConnectorIDs, at); err != nil {
			return false
		}
	}
	return true
}
