package publication

import (
	"context"
	"errors"
	"time"

	connectorcontract "github.com/dearsprout/sprout/internal/capabilities/connector"
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

// ResolveProactiveSources runs only before the first model step. Its result is
// immutable for this work: resumed preparation never swaps evidence in place.
func (s *Service) ResolveProactiveSources(ctx context.Context, work workdata.Work, original proactivitydata.Packet) (proactivitydata.Packet, error) {
	if !work.KindPolicy().Observation || work.SessionID != original.SessionID || len(original.ConnectorSources) > 4 {
		return proactivitydata.Packet{}, recorderr.ErrInvalid
	}
	err := s.CheckResolution(ctx, work, original)
	if err != nil {
		return proactivitydata.Packet{}, err
	}
	if original.ConnectorResolution != nil || len(original.ConnectorSources) == 0 {
		return original, nil
	}
	checkCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	admitted := []proactivitydata.ConnectorSource{}
	resolution := proactivitydata.ConnectorResolution{Version: 1}
	var unavailableIDs []string
	checked := map[string]time.Time{}
	proofs := map[string]proactivitydata.ConnectorResearchProof{}
	for _, source := range original.ConnectorSources {
		resolution.ObservedSourceIDs = append(resolution.ObservedSourceIDs, source.ID)
		// Give each source a fair part of the total budget. An early slow
		// provider cannot consume the time reserved for a healthy later one.
		sourceCtx, sourceCancel := context.WithTimeout(checkCtx, 10*time.Second/time.Duration(len(original.ConnectorSources)))
		fresh, err := s.freshConnectorResearchCached(sourceCtx, []proactivitydata.ConnectorSource{source}, checked)
		sourceCancel()
		if ctx.Err() != nil {
			return proactivitydata.Packet{}, ctx.Err()
		}
		if err != nil {
			var storage *ConnectorResearchStorageError
			if errors.As(err, &storage) {
				return proactivitydata.Packet{}, err
			}
			if errors.Is(err, connectorcontract.ErrPermissionDenied) || errors.Is(err, recorderr.ErrInvalid) {
				resolution.Denied++
			} else if errors.Is(err, connectorcontract.ErrUnavailable) || errors.Is(err, context.DeadlineExceeded) {
				resolution.Unavailable++
				unavailableIDs = append(unavailableIDs, source.ID)
			} else {
				return proactivitydata.Packet{}, err
			}
			continue
		}
		admitted = append(admitted, source)
		for id, proof := range fresh.Value(proactivitydata.ConnectorResearchProofKey{}).(map[string]proactivitydata.ConnectorResearchProof) {
			proofs[id] = proof
		}
	}
	// Retry transient failures in this same work before any model sees a
	// reduced snapshot. Third attempt may continue independent facts. Never
	// create recurring observations from an exhausted provider or old text.
	if resolution.Unavailable > 0 && work.Failures < 2 {
		return proactivitydata.Packet{}, connectorcontract.ErrUnavailable
	}
	ctx = context.WithValue(ctx, proactivitydata.ConnectorResearchProofKey{}, proofs)
	return s.SaveResolution(ctx, work, original, admitted, resolution, unavailableIDs)
}
