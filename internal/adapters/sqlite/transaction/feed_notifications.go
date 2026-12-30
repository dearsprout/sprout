package transaction

import (
	"context"
	"encoding/json"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	deliverydata "github.com/dearsprout/sprout/internal/features/delivery/contract"
	feeddata "github.com/dearsprout/sprout/internal/features/feed/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
)

// Runs inside the publication transaction: neither drafts nor empty editions
// can create an alert. The unique key is shared by all retries of this slot.
func EnqueueFeedEdition(ctx context.Context, tx *common.Tx, id string, count int, now time.Time) error {
	if count < 1 {
		return nil
	}
	var slot, session string
	var enabled bool
	var raw []byte
	err := tx.QueryRowContext(ctx, `SELECT COALESCE(f.slot_id,''),w.session_id,s.is_edition_notification_enabled,p.settings_json
 FROM feed_runs f JOIN active_work_items w USING(work_id)
 JOIN active_session_settings p USING(session_id) CROSS JOIN feed_schedule s
 WHERE f.work_id=?1`, id).Scan(&slot, &session, &enabled, &raw)
	if err != nil {
		return err
	}
	if !enabled || feeddata.ScheduledLane(slot) != feeddata.LaneEdition {
		return nil
	}
	var settings workdata.Settings
	if err = json.Unmarshal(raw, &settings); err != nil {
		return err
	}
	if deliverydata.Quiet(settings, now) {
		return nil
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO ios_notifications(installation_id,session_id,target_kind,dedupe_key,feed_work_id,new_count,expires_at)
 SELECT p.installation_id,?1,'feed',?2,?3,?4,?5 FROM ios_notification_settings p
 WHERE (`+NotificationPermission+`) AND (p.foreground_expires_at IS NULL OR p.foreground_expires_at<=?6)
 ON CONFLICT(installation_id,dedupe_key) DO NOTHING`, session, "edition:"+slot, id, count, common.TimeBind(now.Add(feeddata.EditionNotificationLifetime)), common.TimeBind(now))
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO web_push_deliveries(subscription_id,session_id,feed_work_id,edition_slot_id,new_count,expires_at)
		SELECT p.subscription_id,?1,?2,?3,?4,?5 FROM web_push_subscriptions p JOIN active_sessions s ON s.session_id=?1
		WHERE p.is_enabled AND s.archived_at IS NULL
		ON CONFLICT(subscription_id,edition_slot_id) DO NOTHING`, session, id, slot, count, common.TimeBind(now.Add(feeddata.EditionNotificationLifetime)))
	return err
}
