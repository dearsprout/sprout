package publication

import (
	"context"
	"time"

	"github.com/dearsprout/sprout/internal/features/delivery"

	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"
)

func (s *Service) SetProactiveDeliveryReviewer(review func(context.Context, proactivitydata.DeliveryPacket) (proactivitydata.DeliveryDecision, error)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.review = review
}

// DispatchProactiveDelivery is called by the private worker, never Tick's
// transaction. No configured model means pending candidates cannot bypass it.
func (s *Service) DispatchProactiveDelivery(ctx context.Context, now time.Time) error {
	s.mu.RLock()
	review := s.review
	s.mu.RUnlock()
	if review == nil {
		return nil
	}
	return delivery.Dispatch(ctx, now, s, review)
}

func (s *Service) CheckDeliverySources(ctx context.Context, packet proactivitydata.DeliveryPacket) error {
	_, err := s.FreshConnectorResearch(ctx, packet.ConnectorSources)
	return err
}

func (s *Service) PublishDelivery(ctx context.Context, packet proactivitydata.DeliveryPacket, decision proactivitydata.DeliveryDecision) error {
	check, cancel := context.WithTimeout(ctx, 10*time.Second)
	fresh, err := s.FreshConnectorResearch(check, packet.ConnectorSources)
	if err != nil {
		cancel()
		return err
	}
	// Keep the proof values but not the short checker deadline for commit.
	fresh, err = s.FreshPublicResearch(fresh, packet.SessionID, packet.PublicSources)
	if err != nil {
		cancel()
		return err
	}
	publicProofs := fresh.Value(proactivitydata.PublicResearchProofKey{})
	proofs := fresh.Value(proactivitydata.ConnectorResearchProofKey{})
	cancel()
	if proofs != nil {
		ctx = context.WithValue(ctx, proactivitydata.ConnectorResearchProofKey{}, proofs)
	}
	if publicProofs != nil {
		ctx = context.WithValue(ctx, proactivitydata.PublicResearchProofKey{}, publicProofs)
	}
	return s.CommitDelivery(ctx, packet, decision)
}

// Recheck local state and upstream permission between model calls. No database
// transaction or writer lock spans the gateway. A local recheck afterwards
// catches changes made while waiting for the gateway response.
func (s *Service) ValidateProactiveDeliverySnapshot(ctx context.Context, packet proactivitydata.DeliveryPacket) error {
	if err := s.CheckDeliveryLease(ctx, packet); err != nil {
		return err
	}
	if _, err := s.FreshPublicResearch(ctx, packet.SessionID, packet.PublicSources); err != nil {
		return err
	}
	if _, err := s.FreshConnectorResearch(ctx, packet.ConnectorSources); err != nil {
		return err
	}
	return s.CheckDeliveryLease(ctx, packet)
}
