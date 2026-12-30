package ideas

import (
	"context"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	data "github.com/dearsprout/sprout/internal/features/proactivity/contract"
)

// A first, unreviewed reservation may be discarded. Its opportunity,
// outbox item and originating work remain intact.
func (s *IdeasStore) PauseDelivery(ctx context.Context, p data.DeliveryPacket) error {
	return s.Write(ctx, func(tx *common.Tx) error {
		if _, err := tx.ExecContext(ctx, "DELETE FROM proactivity_delivery_turns WHERE delivery_id=? AND lease_token=? AND status='pending' AND attempt_count=1", p.Key, p.Token); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, "UPDATE proactivity_delivery_turns SET attempt_count=attempt_count-1,lease_expires_at=utc_now() WHERE delivery_id=? AND lease_token=? AND status='pending' AND attempt_count>1", p.Key, p.Token)
		return err
	})
}
