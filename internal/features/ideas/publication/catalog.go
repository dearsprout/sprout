package publication

import (
	"context"
	"time"

	ideasdata "github.com/dearsprout/sprout/internal/features/ideas/contract"
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func (s *Service) ExecuteIdea(ctx context.Context, ideaID string, input ideasdata.ExecuteInput) (ideasdata.Execution, error) {
	input, err := input.Normalize()
	if err != nil {
		return ideasdata.Execution{}, err
	}
	// Existing request receipts remain replayable even after source access is
	// revoked. A new activation must obtain fresh authorization before writing.
	exists, err := s.HasExecution(ctx, input.RequestID)
	if err != nil {
		return ideasdata.Execution{}, err
	}
	if !exists {
		owner, sources, public, found, err := s.ActivationSources(ctx, ideaID, input.SessionID)
		if err != nil {
			return ideasdata.Execution{}, err
		}
		if found {
			ctx, err = s.FreshPublicResearch(ctx, owner, public)
			if err != nil {
				return ideasdata.Execution{}, recorderr.ErrNotFound
			}
		}
		ctx, err = s.FreshConnectorResearch(ctx, sources)
		if err != nil {
			return ideasdata.Execution{}, recorderr.ErrNotFound
		}
	}
	return s.CommitExecution(ctx, ideaID, input)
}

// IdeaCatalog exposes only the active primary's cards in this authorized
// instance. Reading remains an instance-independent built-in fallback.
func (s *Service) IdeaCatalog(ctx context.Context) ([]ideasdata.Summary, error) {
	items, err := s.CatalogEntries(ctx)
	if err != nil {
		return nil, err
	}
	// Release the query connection before live checks and bound the entire
	// catalog request. Cards sharing authorization reuse this request's receipt.
	checkCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	locallyCurrent, err := s.CatalogLocal(checkCtx, items)
	if err != nil {
		return nil, err
	}
	checked := map[string]time.Time{}
	publicChecked := map[string]publicReadObservation{}
	list := []ideasdata.Summary{}
	sources := make(map[string][]string)
	for _, e := range items {
		if locallyCurrent[e.Item.ID] && proactivitydata.SourcesCurrent(e.Sources, time.Now()) && s.CapabilityResearchCurrent(checkCtx, e.SessionID, e.Research) == nil {
			if _, err := s.freshConnectorResearchCached(checkCtx, e.ConnectorSources, checked); err != nil {
				continue
			}
			if _, err := s.freshPublicResearchCached(checkCtx, e.SessionID, e.Sources, publicChecked); err != nil {
				continue
			}
			if !s.IdeaReadCurrent(checkCtx, e.Item.ID, e.SessionID, e.Sources, e.Local, e.Research) {
				continue
			}
			list = append(list, e.Item)
			sources[e.Item.ID] = e.Refs
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	list = append(list, s.rules.List()...)
	// Retain the final visibility check after the live source checks. A
	// hidden card contributes only source IDs, never its protected content.
	suppressed, votes, err := s.CatalogPreferences(ctx, sources)
	if err != nil {
		return nil, err
	}
	visible := make([]ideasdata.Summary, 0, len(list))
	for _, item := range list {
		if !suppressed[item.ID] {
			visible = append(visible, item)
		}
	}
	s.rules.RankCatalog(visible, sources, votes)
	return visible, nil
}

func (s *Service) IdeaDetail(ctx context.Context, id string) (ideasdata.Detail, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if detail, err := s.rules.Get(id); err == nil {
		return detail, nil
	}
	detail, entry, err := s.OwnedIdea(ctx, id)
	owner, local, research, sources, connectorSources := entry.SessionID, entry.Local, entry.Research, entry.Sources, entry.ConnectorSources
	if err == nil && (s.LocalResearchCurrent(ctx, owner, local) != nil || s.CapabilityResearchCurrent(ctx, owner, research) != nil || !proactivitydata.SourcesCurrent(sources, time.Now())) {
		return ideasdata.Detail{}, recorderr.ErrNotFound
	}
	if err == nil {
		if _, authErr := s.FreshConnectorResearch(ctx, connectorSources); authErr != nil {
			return ideasdata.Detail{}, recorderr.ErrNotFound
		}
	}
	if err == nil {
		if _, readErr := s.FreshPublicResearch(ctx, owner, sources); readErr != nil {
			return ideasdata.Detail{}, recorderr.ErrNotFound
		}
		if !s.IdeaReadCurrent(ctx, id, owner, sources, local, research) {
			return ideasdata.Detail{}, recorderr.ErrNotFound
		}
	}
	return detail, err
}
