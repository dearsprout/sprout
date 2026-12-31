package proactivity

import (
	"context"
	"errors"

	ideasdata "github.com/dearsprout/sprout/internal/features/ideas/contract"
	data "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func MaintenanceCandidates(ctx context.Context, p data.Packet, items []data.MaintenanceRow, retired []data.IdeaRetirement, checks data.MaintenanceChecks) ([]data.IdeaMaintenanceCandidate, error) {
	out := []data.IdeaMaintenanceCandidate{}
	for _, item := range items {
		retiring := false
		for _, r := range retired {
			retiring = retiring || r.Key == item.Candidate.Key
		}
		if retiring {
			continue
		}
		if len(out) >= data.IdeaMaintenanceLimit {
			break
		}
		if !data.MaintenancePublicStructureValid(item.Public) {
			return nil, recorderr.ErrInvalid
		}
		if !connectorHistoryCovered(item.Connectors, p.ConnectorSources) {
			continue
		}
		if item.Context != nil && item.Context.SceneDate == "" && (p.UserContext == nil || p.UserContext.Unavailable || item.Context.Version != p.UserContext.Version) {
			continue
		}
		if err := checks.Skills(ctx, item.Capability); err != nil {
			continue
		}
		if !data.ConnectorResearchProven(ctx, item.Connectors) {
			continue
		}
		current, err := checks.Connectors(ctx, item.Connectors)
		if err != nil {
			return nil, err
		}
		if !current {
			continue
		}
		effective, changed, err := checks.Maintenance(ctx, item.Candidate.EffectiveLocal)
		if errors.Is(err, recorderr.ErrConflict) || errors.Is(err, recorderr.ErrInvalid) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if !changed {
			continue
		}
		c := item.Candidate
		c.PublicSourcesDigest = data.Digest(item.Public)
		effective, err = rebaseMaintenanceSources(item.Original, effective, p.LocalResearch)
		if err != nil {
			return nil, err
		}
		c.EffectiveLocal = effective
		c.OriginalLocalDigest = data.Digest(item.Original)
		seenGoals := map[string]bool{}
		for _, source := range c.EffectiveLocal.Sources() {
			if source.Goal == nil || seenGoals[source.Goal.ID] {
				continue
			}
			g := *source.Goal
			different := false
			for _, old := range item.Candidate.EffectiveLocal.Sources() {
				different = different || old.ID == source.ID && old.Digest != source.Digest
			}
			if different {
				c.ChangedGoals = append(c.ChangedGoals, g)
				seenGoals[g.ID] = true
			}
		}
		c.ContractDigest = data.Digest(struct {
			Detail   ideasdata.Detail
			Sections map[string]string
			Build    *ideasdata.BuildSpec
		}{c.Detail, c.Sections, c.Build})
		out = append(out, c)
	}
	return out, nil
}

func CheckMaintenanceResults(b data.IdeaMaintenanceBatch, p data.Packet, current []data.IdeaMaintenanceCandidate) error {
	seen := map[string]bool{}
	for _, candidate := range b.Candidates {
		if seen[candidate.IdeaID] {
			return recorderr.ErrInvalid
		}
		seen[candidate.IdeaID] = true
		found := false
		for _, now := range current {
			found = found || data.Digest(candidate) == data.Digest(now)
		}
		if !found {
			return recorderr.ErrConflict
		}
	}
	seen = map[string]bool{}
	for _, result := range b.Results {
		d, review := result.Decision, result.Review
		var candidate *data.IdeaMaintenanceCandidate
		for i := range b.Candidates {
			if b.Candidates[i].IdeaID == d.IdeaID {
				candidate = &b.Candidates[i]
			}
		}
		if candidate == nil || seen[d.IdeaID] || !candidate.ValidateDecision(p, d) || review.IdeaID != d.IdeaID || !data.Text(review.Reason, 1600) {
			return recorderr.ErrInvalid
		}
		seen[d.IdeaID] = true
	}
	return nil
}

// The fixed snapshot includes immutable source bindings. Even excluded cards
// retain the same local/authorization checks; exclusions only suppress writes.
func CompareMaintenanceCandidates(fixed, current []data.IdeaMaintenanceCandidate) error {
	if len(fixed) > data.IdeaMaintenanceLimit {
		return recorderr.ErrInvalid
	}
	seen := map[string]bool{}
	for _, c := range fixed {
		if seen[c.IdeaID] || !c.ContractValid() || c.PublicSourcesDigest == "" {
			return recorderr.ErrInvalid
		}
		seen[c.IdeaID] = true
		found := false
		for _, now := range current {
			found = found || data.Digest(c) == data.Digest(now)
		}
		if !found {
			return recorderr.ErrConflict
		}
	}
	return nil
}

func MergeExclusions(candidates []data.IdeaMaintenanceCandidate, excluded, recorded []data.IdeaMaintenanceExclusion) ([]data.IdeaMaintenanceExclusion, error) {
	if !data.MaintenanceExclusionsValid(candidates, excluded) || !data.MaintenanceExclusionsValid(candidates, recorded) {
		return nil, recorderr.ErrInvalid
	}
	out := append([]data.IdeaMaintenanceExclusion(nil), excluded...)
	for _, prior := range recorded {
		if !data.MaintenanceExcluded(out, prior.IdeaID) {
			out = append(out, prior)
		}
	}
	return out, nil
}

// Rebase on the original contract's dependencies plus this review's bounded
// current context. The last review was checked above, but its unrelated old
// context does not accumulate forever. Every original dependency remains.
func rebaseMaintenanceSources(original, verified, current *data.LocalResearch) (*data.LocalResearch, error) {
	if original == nil || verified == nil || current == nil {
		return nil, recorderr.ErrConflict
	}
	values := map[string]data.LocalSource{}
	for _, source := range verified.Sources() {
		values[source.ID] = source
	}
	next := *original
	next.Maintenance = true
	next.Searches = append([]data.LocalSearch{}, original.Searches...)
	seen := map[string]data.LocalSource{}
	copySources := func(sources []data.LocalSource) ([]data.LocalSource, error) {
		out := make([]data.LocalSource, len(sources))
		for i, old := range sources {
			value, ok := values[old.ID]
			if !ok {
				return nil, recorderr.ErrConflict
			}
			out[i] = value
			seen[value.ID] = value
		}
		return out, nil
	}
	var err error
	if next.Baseline, err = copySources(original.Baseline); err != nil {
		return nil, err
	}
	for i := range next.Searches {
		if next.Searches[i].Sources, err = copySources(original.Searches[i].Sources); err != nil {
			return nil, err
		}
	}
	for _, source := range current.Baseline {
		if prior, ok := seen[source.ID]; ok {
			if data.Digest(prior) != data.Digest(source) {
				return nil, recorderr.ErrConflict
			}
			continue
		}
		next.Baseline = append(next.Baseline, source)
		seen[source.ID] = source
	}
	next.ReviewSources = nil
	for _, search := range current.Searches {
		for _, source := range search.Sources {
			if prior, ok := seen[source.ID]; ok {
				if data.Digest(prior) != data.Digest(source) {
					return nil, recorderr.ErrConflict
				}
				continue
			}
			next.ReviewSources = append(next.ReviewSources, source)
			seen[source.ID] = source
		}
	}
	sources := next.Sources()
	if len(sources) == 0 || !next.Valid(sources[0].SessionID) {
		return nil, recorderr.ErrInvalid
	}
	return &next, nil
}
