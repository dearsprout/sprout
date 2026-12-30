package daily

import (
	"context"
	"encoding/json"
	"errors"

	data "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	"github.com/dearsprout/sprout/internal/features/proactivity/observer"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/shared/record"
)

// Keep the new admission's watermark, scope and grant snapshot. Only copy
// completed research after validating it against that admission. A later
// catch-up must never select an already processed chat draft again.
func (r *Service) restore(ctx context.Context, w workdata.Work, cp *Checkpoint, raw json.RawMessage, paired bool, save func() error) error {
	var prior observer.ProactiveCheckpoint
	if cp.Packet.LocalResearch == nil || json.Unmarshal(raw, &prior) != nil || !prior.ValidDraft(w.SessionID) || !prior.CompleteResearch() || prior.Proposal == nil ||
		prior.Packet.ResearchEpoch != cp.Packet.ResearchEpoch || prior.Packet.Signature != cp.Packet.Signature ||
		data.Digest(prior.Packet.Trigger) != data.Digest(cp.Packet.Trigger) || data.Digest(prior.Packet.LocalResearch.Baseline) != data.Digest(cp.Packet.LocalResearch.Baseline) ||
		paired && (prior.Selection != nil || !prior.Packet.ObservedAt.Equal(cp.Packet.ObservedAt)) {
		if paired {
			return record.ErrConflict
		}
		return nil
	}
	snapshot := cp.Packet
	snapshot.LocalResearch = prior.Packet.LocalResearch
	snapshot.CapabilityResearch = prior.Packet.CapabilityResearch
	snapshot.Research = prior.Packet.Research
	if err := r.ValidateEvidence(ctx, w, snapshot); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var bad data.PublicChanges
		if errors.As(err, &bad) {
			if !bad.Remove(&snapshot, prior.Proposal, nil) {
				return record.ErrInvalid
			}
		} else if !paired {
			return nil
		} else {
			return err
		}
	}
	if observer.ValidateLocalFindings(snapshot, prior.LocalReports.User, false, false) != nil || observer.ValidateLocalFindings(snapshot, prior.LocalReports.Goals, true, false) != nil {
		return record.ErrInvalid
	}
	cp.Packet = snapshot
	cp.LocalStage, cp.LocalQueries, cp.LocalReports, cp.ResearchStatus = prior.LocalStage, prior.LocalQueries, prior.LocalReports, prior.ResearchStatus
	if paired {
		cp.Drafts = prior.Proposal.Opportunities
	}
	return save()
}
