package observer

import (
	"context"
	"errors"

	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

// Recheck before and after every model boundary, including optional copy
// repair. A saved draft does not preserve permission to expose its sources.
func (r *Service) ValidateEvidence(ctx context.Context, work workdata.Work, packet proactivitydata.Packet) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := r.ValidateProactiveCapabilities(ctx, work.SessionID, packet.CapabilityResearch); err != nil {
		return err
	}
	if validator, ok := r.Store.(interface {
		ValidateProactiveSources(context.Context, workdata.Work, proactivitydata.Packet) error
	}); ok {
		return validator.ValidateProactiveSources(ctx, work, packet)
	}
	return recorderr.ErrInvalid
}

func (r *Service) checkpointEvidence(ctx context.Context, work workdata.Work, cp *ProactiveCheckpoint, save func() error) error {
	err := r.ValidateEvidence(ctx, work, cp.Packet)
	var bad proactivitydata.PublicChanges
	if !errors.As(err, &bad) {
		return err
	}
	return cp.dropPublic(bad, save)
}

func (cp *ProactiveCheckpoint) dropPublic(bad proactivitydata.PublicChanges, save func() error) error {
	if !bad.Remove(&cp.Packet, cp.Proposal, cp.Selection) {
		return recorderr.ErrInvalid
	}
	return save()
}
