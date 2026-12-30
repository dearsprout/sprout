package publication

import (
	"context"
	"errors"
	"slices"
	"time"

	connectorcontract "github.com/dearsprout/sprout/internal/capabilities/connector"
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	"github.com/dearsprout/sprout/internal/shared/telemetry"
)

// Only the instance host configures these plans and this live checker. Neither
// the model nor an HTTP caller may nominate an account or mint authorization.
func (s *Service) SetConnectorResearch(plans []string, authorize func(context.Context, connectorcontract.SyncAuthorization) (connectorcontract.SyncAuthorization, error)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.plans = slices.Clone(plans)
	s.SetResearchPlans(plans)
	s.authorize = authorize
}

// A local transaction failure is not a provider availability observation.
// Preserve its cause so workers retry it rather than discard authorized facts.
type ConnectorResearchStorageError struct{ cause error }

func (e *ConnectorResearchStorageError) Error() string {
	return "connector research storage check failed: " + e.cause.Error()
}

func (e *ConnectorResearchStorageError) Unwrap() error { return e.cause }

// Slow live checks occur outside the global writer transaction. Proofs live
// only for this call, never in persisted work or across a process restart.
func (s *Service) FreshConnectorResearch(ctx context.Context, sources []proactivitydata.ConnectorSource) (context.Context, error) {
	return s.freshConnectorResearchCached(ctx, sources, nil)
}

func (s *Service) freshConnectorResearchCached(ctx context.Context, sources []proactivitydata.ConnectorSource, checked map[string]time.Time) (context.Context, error) {
	if len(sources) == 0 {
		return ctx, nil
	}
	if len(sources) > 4 {
		return ctx, recorderr.ErrInvalid
	}
	s.mu.RLock()
	plans := slices.Clone(s.plans)
	authorize := s.authorize
	s.mu.RUnlock()
	if authorize == nil || len(plans) == 0 {
		return ctx, connectorcontract.ErrPermissionDenied
	}
	checkCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	// Reject a superseded owner/content/version before even probing its account.
	err := s.CheckConnectorBindings(checkCtx, plans, sources)
	if err != nil {
		if errors.Is(err, connectorcontract.ErrPermissionDenied) {
			return ctx, err
		}
		return ctx, &ConnectorResearchStorageError{err}
	}
	if checked == nil {
		checked = map[string]time.Time{}
	}
	proofs := map[string]proactivitydata.ConnectorResearchProof{}
	for _, source := range sources {
		if !source.Valid(time.Now()) {
			return ctx, connectorcontract.ErrPermissionDenied
		}
		digest := source.Authorization.Digest()
		at, ok := checked[digest]
		if !ok || time.Since(at) > 15*time.Second {
			current, err := authorize(checkCtx, source.Authorization)
			if err != nil {
				if ctx.Err() != nil {
					return ctx, ctx.Err()
				}
				if errors.Is(err, connectorcontract.ErrPermissionDenied) || errors.Is(err, connectorcontract.ErrApprovalRequired) || errors.Is(err, connectorcontract.ErrNotFound) {
					return ctx, connectorcontract.ErrPermissionDenied
				}
				return ctx, connectorcontract.ErrUnavailable
			}
			if !current.Valid() || current.Digest() != digest {
				return ctx, connectorcontract.ErrPermissionDenied
			}
			at = time.Now()
			checked[digest] = at
		}
		proofs[source.ID] = proactivitydata.ConnectorResearchProof{Source: proactivitydata.Digest(source), At: at}
	}
	// The gateway call may outlive a local owner/plan/content change. Reads and
	// model calls have no later writer transaction to catch it for them.
	s.mu.RLock()
	plans = slices.Clone(s.plans)
	s.mu.RUnlock()
	err = s.CheckConnectorBindings(checkCtx, plans, sources)
	if err != nil {
		if errors.Is(err, connectorcontract.ErrPermissionDenied) {
			return ctx, err
		}
		return ctx, &ConnectorResearchStorageError{err}
	}
	fresh := context.WithValue(ctx, proactivitydata.ConnectorResearchProofKey{}, proofs)
	if !proactivitydata.ConnectorResearchProven(fresh, sources) {
		return ctx, connectorcontract.ErrUnavailable
	}
	return fresh, nil
}

func (s *Service) ValidateProactiveSources(ctx context.Context, work workdata.Work, p proactivitydata.Packet) error {
	if work.SessionID != p.SessionID {
		return recorderr.ErrInvalid
	}
	if err := s.CheckObservationOwner(ctx, p); err != nil {
		return err
	}
	for _, source := range p.ConnectorSources {
		if source.SessionID != p.SessionID {
			return recorderr.ErrInvalid
		}
	}
	if err := s.CheckObservationLease(ctx, work, p); err != nil {
		return err
	}
	if !p.Research.Valid() {
		return recorderr.ErrInvalid
	}
	_, bad, err := s.checkPublicPages(ctx, p.SessionID, proactivitydata.PublicPacketSources(p))
	if err != nil {
		return err
	}
	if _, err = s.FreshConnectorResearch(ctx, p.ConnectorSources); err != nil {
		telemetry.Logger(ctx).InfoContext(ctx, proactivitydata.EvidenceChangeEvent, "reason", "connector_access_changed")
		return err
	}
	if err = s.CheckObservationLease(ctx, work, p); err != nil {
		return err
	}
	if len(bad) > 0 {
		return bad
	}
	return nil
}

// A dedicated worker dispatches source-derived messages immediately after
// live checks. The ordinary local tick never waits on the connector gateway.
func (s *Service) DispatchConnectorResearch(ctx context.Context, now time.Time) error {
	items, err := s.DueResearch(ctx, now)
	if err != nil {
		return err
	}
	for _, item := range items {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		fresh, err := s.FreshConnectorResearch(ctx, item.Sources)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if errors.Is(err, connectorcontract.ErrPermissionDenied) || errors.Is(err, recorderr.ErrInvalid) {
				err = s.ExpireResearch(ctx, item)
			} else {
				err = s.DeferResearch(ctx, item.Key, time.Now().Add(30*time.Second))
			}
			if err != nil {
				return err
			}
			continue
		}
		if err := s.DispatchResearch(fresh, item); err != nil {
			return err
		}
	}
	return nil
}
