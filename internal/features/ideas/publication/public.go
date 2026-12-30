package publication

import (
	"context"
	"errors"
	"time"

	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	publicwebcontract "github.com/dearsprout/sprout/internal/shared/publicweb"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	"github.com/dearsprout/sprout/internal/shared/telemetry"
)

// SetPublicReader is a host-only dependency injection point. Reader results are
// still checked against the complete, immutable authored source. No HTTP input
// can install a reader or mint a proof.
func (s *Service) SetPublicReader(reader func(context.Context, string) (publicwebcontract.Page, error)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reader = reader
}

type publicReadObservation struct {
	Page publicwebcontract.Page
	At   time.Time
}

func (s *Service) FreshPublicResearch(ctx context.Context, session string, sources []proactivitydata.PublicSource) (context.Context, error) {
	return s.freshPublicResearchCached(ctx, session, sources, nil)
}

// Each call has a total 15-second budget (also bounded by its caller), not one
// unbounded timeout per page. The optional cache belongs only to one request.
func (s *Service) freshPublicResearchCached(ctx context.Context, session string, sources []proactivitydata.PublicSource, checked map[string]publicReadObservation) (context.Context, error) {
	if session == "" || !proactivitydata.SourcesCurrent(sources, time.Now()) {
		return ctx, recorderr.ErrInvalid
	}
	s.mu.RLock()
	reader := s.reader
	s.mu.RUnlock()
	if reader == nil {
		reader = func(context.Context, string) (publicwebcontract.Page, error) {
			return publicwebcontract.Page{}, recorderr.ErrInvalid
		}
	}
	check, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if checked == nil {
		checked = map[string]publicReadObservation{}
	}
	proofs := map[string]proactivitydata.PublicResearchProof{}
	prior, _ := ctx.Value(proactivitydata.PublicResearchProofKey{}).(map[string]proactivitydata.PublicResearchProof)
	for key, proof := range prior {
		proofs[key] = proof
	}
	for _, source := range sources {
		if err := check.Err(); err != nil {
			return ctx, err
		}
		if source.Page == nil {
			return ctx, recorderr.ErrInvalid
		}
		url := source.Page.URL
		observation, ok := checked[url]
		if !ok || time.Since(observation.At) > 30*time.Second {
			page, err := reader(check, url)
			if err != nil {
				return ctx, err
			}
			if err := check.Err(); err != nil {
				return ctx, err
			}
			observation = publicReadObservation{page, time.Now()}
			checked[url] = observation
		}
		if !source.Matches(observation.Page) {
			return ctx, recorderr.ErrConflict
		}
		proofs[proactivitydata.PublicProofID(session, source)] = proactivitydata.PublicResearchProof{Session: session, Source: proactivitydata.Digest(source), At: observation.At}
	}
	fresh := context.WithValue(ctx, proactivitydata.PublicResearchProofKey{}, proofs)
	if !proactivitydata.PublicResearchProven(fresh, session, sources) {
		return ctx, recorderr.ErrConflict
	}
	return fresh, nil
}

// Only preparation may discard a failed source. Existing published cards,
// delivery and activation still require strict proof of every original page.
func (s *Service) checkPublicPages(ctx context.Context, session string, sources []proactivitydata.PublicSource) (context.Context, proactivitydata.PublicChanges, error) {
	bad := proactivitydata.PublicChanges{}
	checked := map[string]publicReadObservation{}
	for _, source := range sources {
		reason := ""
		if !source.ExpiresAt.After(time.Now()) {
			reason = "public_expired"
		} else {
			call, cancel := context.WithTimeout(ctx, 15*time.Second/time.Duration(len(sources)))
			fresh, err := s.freshPublicResearchCached(call, session, []proactivitydata.PublicSource{source}, checked)
			cancel()
			if ctx.Err() != nil {
				return ctx, nil, ctx.Err()
			}
			switch {
			case err == nil:
				ctx = context.WithValue(ctx, proactivitydata.PublicResearchProofKey{}, fresh.Value(proactivitydata.PublicResearchProofKey{}))
				continue
			case errors.Is(err, recorderr.ErrConflict):
				reason = "public_changed"
			case errors.Is(err, context.DeadlineExceeded):
				reason = "public_timeout"
			default:
				reason = "public_unavailable"
			}
		}
		bad[source.ID] = reason
		telemetry.Logger(ctx).InfoContext(ctx, proactivitydata.EvidenceChangeEvent, "reason", reason)
	}
	return ctx, bad, nil
}

// The proposal and selection were structurally validated before this call.
// Do not require a live timestamp here. Expiry is settled per source.
func publicProposalSources(p proactivitydata.Packet, proposal proactivitydata.Proposal) []proactivitydata.PublicSource {
	ids := map[string]bool{}
	for _, idea := range proposal.Ideas {
		for _, id := range idea.EvidenceSourceIDs {
			ids[id] = true
		}
	}
	for _, o := range proposal.Opportunities {
		for _, id := range o.EvidenceSourceIDs {
			ids[id] = true
		}
	}
	var out []proactivitydata.PublicSource
	for _, s := range proactivitydata.PublicPacketSources(p) {
		if ids[s.ID] {
			out = append(out, s)
		}
	}
	return out
}
