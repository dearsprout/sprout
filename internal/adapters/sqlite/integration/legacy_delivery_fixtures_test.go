package integration_test

import (
	"context"
	"testing"

	sqlite "github.com/dearsprout/sprout/internal/adapters/sqlite"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	"github.com/dearsprout/sprout/internal/features/ideas"
	ideasdata "github.com/dearsprout/sprout/internal/features/ideas/contract"
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"
)

// reviewedLegacyIdea binds an explicitly successful synthetic assessment to the
// final fixture content. Call after all mutations; never alter builder defaults.
func reviewedLegacyIdea(t *testing.T, p ideasdata.Proposal) ideasdata.Proposal {
	t.Helper()
	contract, err := ideas.CompileReview(t.Context(), p)
	sqltest.Require(t, err)
	assessment := ideasdata.Assessment{Key: contract.Key, Digest: contract.Digest,
		Feasibility: 4, Personalization: 4, Novelty: 4, Value: 4, Craft: 4,
		Reason: "Synthetic fixture: actual compiled content satisfies its selected items."}
	for _, item := range contract.Items {
		assessment.Bindings = append(assessment.Bindings, ideasdata.ReviewBinding{ItemID: item.ItemID, TargetDigest: item.Digest, Fulfilled: true, Quote: item.Content})
	}
	sqltest.Require(t, contract.Validate(assessment))
	p.Review = &assessment
	sqltest.Require(t, ideas.CheckReview(t.Context(), p))
	return p
}

// acceptLegacyDelivery explicitly supplies a controlled successful review for
// tests of persistence/authorization. It does not bypass any Store checks.
func acceptLegacyDelivery(t *testing.T, s *sqlite.Store) {
	t.Helper()
	s.SetProactiveDeliveryReviewer(func(_ context.Context, packet proactivitydata.DeliveryPacket) (proactivitydata.DeliveryDecision, error) {
		if packet.Token == "" || packet.SessionID == "" || packet.Context.SessionID != packet.SessionID {
			t.Error("delivery review did not receive a session-bound leased snapshot")
			return proactivitydata.DeliveryDecision{}, nil
		}
		return proactivitydata.DeliveryDecision{Send: true, Text: packet.Draft}, nil
	})
}
