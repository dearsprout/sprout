package contract

import "time"

func MaintenanceExclusion(c IdeaMaintenanceCandidate, reason, stage string) IdeaMaintenanceExclusion {
	return IdeaMaintenanceExclusion{IdeaID: c.IdeaID, CandidateDigest: Digest(c), SourcesDigest: c.PublicSourcesDigest, Reason: reason, Stage: stage, ObservedAt: time.Now().UTC()}
}

func MaintenancePublicStructureValid(sources []PublicSource) bool {
	if len(sources) > 9 {
		return false
	}
	seen := map[string]bool{}
	for _, s := range sources {
		if seen[s.ID] || s.RetrievedAt.After(time.Now()) || !s.Valid(s.RetrievedAt) {
			return false
		}
		seen[s.ID] = true
	}
	return true
}
