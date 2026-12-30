package daily

import (
	"encoding/json"

	ideasdata "github.com/dearsprout/sprout/internal/features/ideas/contract"

	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"
)

func (cp *ProactiveIdeaMaintenanceCheckpoint) ValidShape() bool {
	if cp == nil || cp.Version != 2 || !proactivitydata.MaintenanceExclusionsValid(cp.Candidates, cp.Exclusions) || cp.Cursor < 0 || cp.Cursor > len(cp.Candidates) || cp.Done && cp.Cursor != len(cp.Candidates) {
		return false
	}
	if cp.Cursor < len(cp.Candidates) && cp.Cursor%maintenanceBatchSize != 0 {
		return false
	}
	done := (cp.Cursor + maintenanceBatchSize - 1) / maintenanceBatchSize
	if len(cp.Batches) < done || len(cp.Batches) > done+1 || cp.Done && len(cp.Batches) != done {
		return false
	}
	for i, b := range cp.Batches {
		{
			if i*maintenanceBatchSize >= len(cp.Candidates) {
				return false
			}
			allowed := cp.Candidates[i*maintenanceBatchSize : min((i+1)*maintenanceBatchSize, len(cp.Candidates))]
			for _, ids := range [][]string{b.DecisionIDs, b.ReviewIDs} {
				seen := map[string]bool{}
				for _, id := range ids {
					found := false
					for _, c := range allowed {
						found = found || c.IdeaID == id
					}
					if !found || seen[id] {
						return false
					}
					seen[id] = true
				}
			}
			for _, id := range b.ReviewIDs {
				if !maintenanceHasID(b.DecisionIDs, id) {
					return false
				}
			}
			validateInput := func(raw json.RawMessage, ids []string) bool {
				if len(raw) == 0 {
					return len(ids) == 0 || b.Failure != ""
				}
				var parsed struct {
					Candidates []MaintenanceProjection `json:"candidates"`
				}
				if json.Unmarshal(raw, &parsed) != nil || len(parsed.Candidates) != len(ids) {
					return false
				}
				for j, projection := range parsed.Candidates {
					if projection.IdeaID != ids[j] {
						return false
					}
					found := false
					for _, c := range allowed {
						if c.IdeaID == ids[j] {
							expected, _ := maintenanceInput(proactivitydata.Packet{}, []proactivitydata.IdeaMaintenanceCandidate{c}, nil)
							var value struct {
								Candidates []MaintenanceProjection `json:"candidates"`
							}
							_ = json.Unmarshal(expected, &value)
							found = proactivitydata.Digest(projection) == proactivitydata.Digest(value.Candidates[0])
						}
					}
					if !found {
						return false
					}
				}
				return true
			}
			if !validateInput(b.Input, b.DecisionIDs) {
				return false
			}
			if len(b.ReviewInput) > 0 {
				var review struct {
					Input json.RawMessage `json:"input"`
				}
				if json.Unmarshal(b.ReviewInput, &review) != nil || !validateInput(review.Input, b.ReviewIDs) {
					return false
				}
			}

			if len(b.ReviewInput) > 0 && (len(b.ReviewInput) > IdeaMaintenanceInputLimit+96000 || b.ReviewInputDigest != proactivitydata.Digest([]byte(b.ReviewInput))) {
				return false
			}
		}

		if i < done && (!b.DecisionDone || !b.ReviewDone) || b.ReviewDone && !b.DecisionDone {
			return false
		}
		if b.InputLimit != IdeaMaintenanceInputLimit || len(b.Input) > IdeaMaintenanceInputLimit {
			return false
		}
		if len(b.Input) > 0 && (b.InputBytes != len(b.Input) || b.InputDigest != proactivitydata.Digest([]byte(b.Input))) {
			return false
		}
	}
	seen := map[string]bool{}
	for _, c := range cp.Candidates {
		if seen[c.IdeaID] || !c.ContractValid() {
			return false
		}
		seen[c.IdeaID] = true
	}
	seen = map[string]bool{}
	for _, r := range cp.Results {
		if seen[r.Decision.IdeaID] || r.Review.IdeaID != r.Decision.IdeaID {
			return false
		}
		seen[r.Decision.IdeaID] = true
		found := false
		for _, c := range cp.Candidates[:cp.Cursor] {
			found = found || c.IdeaID == r.Decision.IdeaID
		}
		if !found {
			return false
		}
	}
	return true
}

func maintenanceHasID(ids []string, id string) bool {
	for _, v := range ids {
		if v == id {
			return true
		}
	}
	return false
}
func maintenanceInput(p proactivitydata.Packet, candidates []proactivitydata.IdeaMaintenanceCandidate, excluded []proactivitydata.IdeaMaintenanceExclusion) (json.RawMessage, []string) {
	projections := []MaintenanceProjection{}
	ids := []string{}
	for _, c := range candidates {
		if proactivitydata.MaintenanceExcluded(excluded, c.IdeaID) {
			continue
		}
		kind := "markdown"
		if c.Build != nil {
			kind = c.Build.Kind
		}
		ids = append(ids, c.IdeaID)
		projections = append(projections, MaintenanceProjection{c.AuthoredAt, c.IdeaID, c.ContractDigest, c.Detail, kind, proactivitydata.Digest(struct {
			Sections map[string]string
			Build    *ideasdata.BuildSpec
		}{c.Sections, c.Build}), c.ChangedGoals})
	}
	users := []proactivitydata.Message{}
	for _, m := range p.WithLocalEvidence().Messages {
		if m.Role == "user" {
			users = append(users, m)
		}
	}
	raw, _ := json.Marshal(struct {
		Candidates   []MaintenanceProjection   `json:"candidates"`
		UserMessages []proactivitydata.Message `json:"userMessages"`
	}{projections, users})
	return raw, ids
}
