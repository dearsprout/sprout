package publication

import (
	"context"

	ideasdata "github.com/dearsprout/sprout/internal/features/ideas/contract"
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func (s *Service) FinishProactivity(ctx context.Context, work workdata.Work, p proactivitydata.Packet, proposal proactivitydata.Proposal, selection proactivitydata.Selection) error {
	if work.Kind != proactivitydata.WorkKind || len(proposal.Ideas)+len(proposal.RetireIdeas) != 0 || p.IdeaMaintenance != nil {
		return recorderr.ErrInvalid
	}
	return s.commitSelection(ctx, work, p, proposal, selection)
}

func (s *Service) FinishIdeas(ctx context.Context, work workdata.Work, p proactivitydata.Packet, proposal proactivitydata.Proposal, selection proactivitydata.Selection) error {
	if work.Kind != ideasdata.WorkKind {
		return recorderr.ErrInvalid
	}
	return s.commitSelection(ctx, work, p, proposal, selection)
}

func (s *Service) commitSelection(ctx context.Context, work workdata.Work, p proactivitydata.Packet, proposal proactivitydata.Proposal, selection proactivitydata.Selection) error {
	for _, idea := range proposal.Ideas {
		if err := s.rules.CheckReview(ctx, idea); err != nil {
			return err
		}
	}
	if p.SessionID != work.SessionID || p.LocalResearch == nil || !p.LocalResearch.Valid(work.SessionID) || !p.CapabilityResearch.Valid(work.SessionID) || p.IdeaMaintenance != nil && p.IdeaMaintenance.Version != 2 {
		return recorderr.ErrInvalid
	}

	if err := p.Validate(proposal); err != nil {
		return err
	}
	ctx, sourceErr := s.FreshConnectorResearch(ctx, p.ConnectorSources)
	if sourceErr != nil {
		return sourceErr
	}
	if err := proposal.FilterOutputs(selection); err != nil {
		return err
	}
	selected, err := proposal.Selected(selection)
	if err != nil {
		return err
	}
	if p.IdeaMaintenance != nil {
		batch := *p.IdeaMaintenance
		batch.Exclusions = append([]proactivitydata.IdeaMaintenanceExclusion(nil), batch.Exclusions...)
		p.IdeaMaintenance = &batch
	}
	// Check the lease before any page reads; merge earlier final-boundary
	// exclusions so a recovered page cannot expand the same work on retry.
	if err := s.PrepareSelection(ctx, work, p.IdeaMaintenance); err != nil {
		return err
	}
	publishing := proposal
	publishing.Opportunities = selected
	public := publicProposalSources(p, publishing)
	ctx, bad, err := s.checkPublicPages(ctx, p.SessionID, public)
	if err != nil {
		return err
	}
	if batch := p.IdeaMaintenance; batch != nil {
		ctx, batch.Exclusions, err = s.FreshMaintenancePublicV2(ctx, p.SessionID, batch.Candidates, batch.Exclusions, "commit")
		if err != nil {
			return err
		}
		if err = s.PersistMaintenanceExclusions(ctx, work, batch); err != nil {
			return err
		}
	}
	return s.CommitSelection(ctx, work, proactivitydata.PreparedSelection{Packet: p, Proposal: proposal, Selection: selection, Selected: selected, Public: public, Bad: bad})
}
