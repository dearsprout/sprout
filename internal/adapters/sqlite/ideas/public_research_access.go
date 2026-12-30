package ideas

import (
	"context"
	"time"

	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"
)

// Candidate identifiers come from the host's maintenance snapshot, never a URL
// supplied by a model. The original sources stay immutable on the stored card.
// A page may be slow while the user changes instance ownership or local facts.
// API reads have no later commit boundary, so repeat those local checks after
// the public reader returns.
func (s *IdeasStore) IdeaReadCurrent(ctx context.Context, id, session string, sources []proactivitydata.PublicSource, local *proactivitydata.LocalResearch, capability *proactivitydata.CapabilityResearch) bool {
	if !proactivitydata.SourcesCurrent(sources, time.Now()) {
		return false
	}
	var eligible bool
	if err := s.Pool.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1`+ownedIdeaFrom+` AND i.idea_id=?1 AND i.owner_session_id=?2)`, id, session).Scan(&eligible); err != nil || !eligible {
		return false
	}
	return s.LocalResearchCurrent(ctx, session, local) == nil && s.CapabilityResearchCurrent(ctx, session, capability) == nil
}
