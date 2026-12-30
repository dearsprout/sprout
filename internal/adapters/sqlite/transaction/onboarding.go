package transaction

import (
	"context"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"strings"
	"time"
)

func CompleteOnboarding(ctx context.Context, tx *common.Tx, sessionID string) error {
	_, err := tx.ExecContext(ctx, `UPDATE onboarding_state SET status='completed',revision=revision+1,updated_at=utc_now()
 WHERE singleton AND session_id=?1 AND status='awaiting_name'`, sessionID)
	return err
}

// Tour copy is optional. If the user speaks after its root turn was admitted,
// expire the pending lesson instead of delivering an outdated interruption.
func validateOnboardingDelivery(ctx context.Context, tx *common.Tx, key, sessionID string, now time.Time) (bool, error) {
	if !strings.HasPrefix(key, "onboarding:") {
		return true, nil
	}
	id := strings.TrimPrefix(key, "onboarding:")
	var current bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM onboarding_handoffs h
 JOIN active_work_items w ON w.work_id=h.delivery_work_id
 WHERE h.delivery_work_id=?1 AND h.session_id=?2 AND w.status='completed'
 AND NOT EXISTS(SELECT 1 FROM active_messages m JOIN active_session_events se USING(event_seq)
 WHERE se.session_id=?2 AND m.role='user' AND m.event_seq > COALESCE((w.metadata_json->>'text')->>'userCursor','0')))`, id, sessionID).Scan(&current)
	if err != nil || current {
		return current, err
	}
	_, err = tx.ExecContext(ctx, `UPDATE deliveries SET status='expired',last_error='onboarding context changed',updated_at=?2 WHERE delivery_id=?1`, key, common.TimeBind(now.Truncate(time.Second)))
	return false, err
}
