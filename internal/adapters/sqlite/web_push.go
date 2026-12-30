package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	notificationsdata "github.com/dearsprout/sprout/internal/features/notifications/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	modernsqlite "modernc.org/sqlite"
)

type WebPushOutbox struct{ *Store }

func (s *Store) WebPushEnabled(ctx context.Context, id string) (bool, error) {
	var enabled bool
	err := s.Pool.QueryRowContext(ctx, `SELECT is_enabled FROM web_push_subscriptions WHERE subscription_id=?`, id).Scan(&enabled)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return enabled, err
}

func (s *Store) SetWebPushSubscription(ctx context.Context, id string, subscription notificationsdata.WebSubscription) error {
	if err := subscription.Validate(); err != nil {
		return err
	}
	data, err := json.Marshal(subscription)
	if err != nil {
		return err
	}
	return s.Write(ctx, func(tx *common.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO web_push_subscriptions(subscription_id,endpoint,subscription_json,is_enabled) VALUES(?1,?2,?3,?4)
			ON CONFLICT(subscription_id) DO UPDATE SET endpoint=excluded.endpoint,subscription_json=excluded.subscription_json,
			is_enabled=excluded.is_enabled,revision=revision+1 WHERE subscription_json IS DISTINCT FROM excluded.subscription_json`,
			id, subscription.Endpoint, string(data), subscription.Enabled)
		if err != nil {
			var sqliteErr *modernsqlite.Error
			if errors.As(err, &sqliteErr) && sqliteErr.Code() == 2067 {
				return recorderr.ErrConflict
			}
			return err
		}
		if subscription.Enabled {
			return nil
		}
		_, err = tx.ExecContext(ctx, `UPDATE web_push_deliveries SET is_finished=1,lease_expires_at=NULL WHERE subscription_id=? AND is_finished=0`, id)
		return err
	})
}

func (s *Store) DeleteWebPushSubscription(ctx context.Context, id string) error {
	_, err := s.Pool.ExecContext(ctx, `DELETE FROM web_push_subscriptions WHERE subscription_id=?`, id)
	return err
}

func (s WebPushOutbox) ClaimNotification(ctx context.Context, now time.Time) (notificationsdata.Delivery, bool, error) {
	var row notificationsdata.Delivery
	err := s.Pool.QueryRowContext(ctx, `WITH candidate AS (
			SELECT notification_id FROM web_push_deliveries
			WHERE is_finished=0 AND next_attempt_at<=?1 AND (lease_expires_at IS NULL OR lease_expires_at<=?1)
			ORDER BY next_attempt_at,notification_id LIMIT 1
		) UPDATE web_push_deliveries AS n SET attempt_count=attempt_count+1,
		  is_finished=(expires_at<=?1),lease_expires_at=CASE WHEN expires_at>?1 THEN ?2 END
		FROM candidate c WHERE n.notification_id=c.notification_id
		RETURNING notification_id,subscription_id,attempt_count,expires_at,
			CASE WHEN feed_work_id IS NULL THEN 'session' ELSE 'feed' END,new_count`, common.TimeBind(now), common.TimeBind(now.Add(20*time.Second))).
		Scan(&row.ID, &row.SubscriptionID, &row.Attempt, common.TimeInto(&row.ExpiresAt), &row.TargetKind, &row.NewCount)
	if errors.Is(err, sql.ErrNoRows) {
		return row, false, nil
	}
	return row, err == nil, err
}

func (s WebPushOutbox) PrepareNotification(ctx context.Context, row notificationsdata.Delivery, now time.Time) (notificationsdata.Prepared, bool, error) {
	return s.NotificationStore.PrepareWebPush(ctx, row, now)
}

func (s WebPushOutbox) CompleteNotification(ctx context.Context, row notificationsdata.Delivery, revision int64, outcome notificationsdata.Outcome, now time.Time) error {
	return s.Write(ctx, func(tx *common.Tx) error {
		next := now
		finished := true
		switch outcome.Kind {
		case notificationsdata.InvalidToken:
			result, err := tx.ExecContext(ctx, `DELETE FROM web_push_subscriptions WHERE subscription_id=?1 AND revision=?2
				AND EXISTS(SELECT 1 FROM web_push_deliveries WHERE notification_id=?3
				AND subscription_id=?1 AND attempt_count=?4 AND is_finished=0 AND lease_expires_at IS NOT NULL)`,
				row.SubscriptionID, revision, row.ID, row.Attempt)
			if err != nil {
				return err
			}
			if common.Affected(result) != 0 {
				return nil
			}
			// A newer registration won the race with a response for the previous endpoint.
			next = now.Add(5 * time.Second)
			finished = !next.Before(row.ExpiresAt)
		case notificationsdata.Retry:
			next = outcome.RetryAt
			finished = !next.Before(row.ExpiresAt)
		}
		_, err := tx.ExecContext(ctx, `UPDATE web_push_deliveries SET is_finished=?3, lease_expires_at=NULL, next_attempt_at=?4
			WHERE notification_id=?1 AND attempt_count=?2 AND is_finished=0 AND lease_expires_at IS NOT NULL`,
			row.ID, row.Attempt, finished, common.TimeBind(next))
		return err
	})
}

func (s *Store) WebPushTarget(ctx context.Context, subscriptionID, notificationID string) (notificationsdata.Target, error) {
	var target notificationsdata.Target
	err := s.Pool.QueryRowContext(ctx, `SELECT n.session_id,COALESCE(m.message_id,''),
			CASE WHEN n.feed_work_id IS NULL THEN 'session' ELSE 'feed' END FROM web_push_deliveries n
		LEFT JOIN active_messages m USING(event_seq) JOIN active_sessions s USING(session_id)
		WHERE n.subscription_id=?1 AND n.notification_id=?2 AND s.archived_at IS NULL AND (n.event_seq IS NULL OR m.event_seq IS NOT NULL)`,
		subscriptionID, notificationID).Scan(&target.SessionID, &target.MessageID, &target.TargetKind)
	return target, transaction.Missing(err)
}
