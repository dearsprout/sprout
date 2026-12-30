package proactivity

import (
	"context"
	"errors"
	"time"

	skills "github.com/dearsprout/sprout/internal/capabilities/skill"
	ideasdata "github.com/dearsprout/sprout/internal/features/ideas/contract"
	data "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

// Historical private drafts may be shown only under one of this packet's
// freshly checked account/policy/owner bindings. They remain historical facts,
// not current observations. Already delivered chat remains user-owned history.
func connectorHistoryCovered(refs, current []data.ConnectorSource) bool {
	for _, ref := range refs {
		covered := false
		for _, source := range current {
			if source.Valid(time.Now()) && ref.Authorization.Valid() && ref.SessionID == source.SessionID && ref.Epoch == source.Epoch && ref.Authorization.Digest() == source.Authorization.Digest() {
				covered = true
				break
			}
		}
		if !covered {
			return false
		}
	}
	return true
}

func ProjectHistory(ctx context.Context, p *data.Packet, checks data.HistoryChecks, rows []data.PriorRecord) error {
	p.History = make([]data.Prior, 0, len(rows))
	for _, r := range rows {
		item := r.Item
		if !r.Visible || item.State != "delivered" && !connectorHistoryCovered(r.Connectors, p.ConnectorSources) {
			item.Key = "withheld:" + data.Digest(item.Key)
			item.Text, item.ReviewReason, item.DeliveryReason = "", "", ""
			item.Reason = "connector source unavailable"
			r.Local = nil
			r.Capability = nil
		}
		p.History = append(p.History, item)
		current := &p.History[len(p.History)-1]
		if current.State != "delivered" {
			if err := checks.Local(ctx, r.Local); err != nil {
				if !errors.Is(err, recorderr.ErrConflict) && !errors.Is(err, recorderr.ErrInvalid) {
					return err
				}
				current.Key = "withheld:" + data.Digest(current.Key)
				current.Text = ""
				current.Reason, current.ReviewReason, current.DeliveryReason = "", "", ""
				continue
			}
			if err := checks.Skills(ctx, r.Capability); err != nil {
				if !errors.Is(err, skills.ErrUnavailable) && !errors.Is(err, recorderr.ErrConflict) {
					return err
				}
				current.Key = "withheld:" + data.Digest(current.Key)
				current.Text = ""
				current.Reason, current.ReviewReason, current.DeliveryReason = "", "", ""
			}
		}
	}

	return nil
}

func ProjectIdeaHistory(ctx context.Context, p *data.Packet, checks data.HistoryChecks, rows []data.IdeaHistoryRecord) error {
	p.IdeaHistory = make([]data.IdeaHistory, 0, len(rows))
	for _, r := range rows {
		item := r.Item
		item.Available = item.Active && data.SourcesCurrent(r.Public, p.ObservedAt)
		if item.Active && !item.Available {
			item.UnavailableReason = "public_source_unavailable"
		}
		p.IdeaHistory = append(p.IdeaHistory, item)
	}
	for i := range p.IdeaHistory {
		item := &p.IdeaHistory[i]
		if err := checks.Local(ctx, rows[i].Local); err != nil {
			if !errors.Is(err, recorderr.ErrConflict) && !errors.Is(err, recorderr.ErrInvalid) {
				return err
			}
			changed, proofErr := checks.Changed(ctx, rows[i].Local)
			if proofErr != nil && !errors.Is(proofErr, recorderr.ErrConflict) && !errors.Is(proofErr, recorderr.ErrInvalid) {
				return proofErr
			}
			pending := proofErr == nil && changed && item.Available
			item.Available = false
			if pending {
				item.UnavailableReason = "needs_revalidation"
			} else {
				item.UnavailableReason = "local_source_unavailable"
				item.Key = "withheld:" + data.Digest(item.Key)
				item.Summary = ideasdata.Summary{}
				continue
			}
		}
		if err := checks.Skills(ctx, rows[i].Capability); err != nil {
			if !errors.Is(err, skills.ErrUnavailable) && !errors.Is(err, recorderr.ErrConflict) {
				return err
			}
			item.Available = false
			item.UnavailableReason = "skill_unavailable"
			item.Key = "withheld:" + data.Digest(item.Key)
			item.Summary = ideasdata.Summary{}
			continue
		}
		// The snapshot is assembled under a transaction and cannot perform HTTP.
		// Preserve the authored card as history, but do not advertise current
		// executability without this call's live page proof.
		if item.Available && !data.PublicResearchProven(ctx, p.SessionID, rows[i].Public) {
			item.Available = false
			item.UnavailableReason = "public_source_unverified"
		}
		refs := rows[i].Connectors
		if len(refs) == 0 {
			continue
		}
		current, err := checks.Connectors(ctx, refs)
		if err != nil {
			return err
		}
		if !current {
			item.Available = false
			item.UnavailableReason = "connector_source_unavailable"
		}
		if !connectorHistoryCovered(refs, p.ConnectorSources) {
			item.Available = false
			item.UnavailableReason = "connector_source_unavailable"
			// Activated results remain in their user-owned apps; this private
			// catalog projection does not reread their source-derived content.
			item.Key = "withheld:" + data.Digest(item.Key)
			item.Summary = ideasdata.Summary{}
		}
	}
	return nil
}
