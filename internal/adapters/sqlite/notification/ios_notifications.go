package notification

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	notificationsdata "github.com/dearsprout/sprout/internal/features/notifications/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	modernsqlite "modernc.org/sqlite"
)

func (s *NotificationStore) IOSNotificationSettings(ctx context.Context, id string) (notificationsdata.Settings, error) {
	id = strings.ToLower(id)
	out := notificationsdata.Settings{Authorization: notificationsdata.Unknown}
	err := s.Pool.QueryRowContext(ctx, `SELECT is_enabled,os_authorization,device_token IS NOT NULL
		FROM ios_notification_settings WHERE installation_id=?1`, id).
		Scan(&out.Enabled, &out.Authorization, &out.TokenRegistered)
	if errors.Is(err, sql.ErrNoRows) {
		return out, nil
	}
	return out, err
}

func (s *NotificationStore) SetIOSNotificationSettings(ctx context.Context, id string, change notificationsdata.SettingsChange) (notificationsdata.Settings, error) {
	id = strings.ToLower(id)
	var out notificationsdata.Settings
	if (change.Authorization != nil && !change.Authorization.Valid()) || len(change.Token) > notificationsdata.MaxTokenBytes ||
		(change.Enabled == nil && change.Authorization == nil && !change.TokenPresent) {
		return out, recorderr.ErrInvalid
	}
	err := s.Write(ctx, func(tx *common.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO ios_notification_settings(installation_id)
			VALUES(?1) ON CONFLICT DO NOTHING`, id); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `UPDATE ios_notification_settings SET
			is_enabled=COALESCE(?2,is_enabled),os_authorization=COALESCE(?3,os_authorization),
			device_token=CASE WHEN ?4 THEN ?5 ELSE device_token END,
			token_revision=CASE WHEN ?4 THEN token_revision+1 ELSE token_revision END,
			token_updated_at=CASE WHEN ?4 THEN utc_now() ELSE token_updated_at END
			WHERE installation_id=?1 RETURNING is_enabled,os_authorization,device_token IS NOT NULL`,
			id, change.Enabled, change.Authorization, change.TokenPresent, change.Token).
			Scan(&out.Enabled, &out.Authorization, &out.TokenRegistered); err != nil {
			var pg *modernsqlite.Error
			if errors.As(err, &pg) && pg.Code() == 2067 {
				return recorderr.ErrConflict
			}
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE ios_notifications AS n SET status='suppressed',lease_expires_at=NULL
			FROM ios_notification_settings p WHERE n.installation_id=?1 AND p.installation_id=n.installation_id
			AND n.status IN ('pending','sending') AND NOT (`+transaction.NotificationPermission+`)`, id)
		return err
	})
	return out, err
}

func (s *NotificationStore) IOSNotificationPresence(ctx context.Context, id string, foreground bool) error {
	id = strings.ToLower(id)
	return s.Write(ctx, func(tx *common.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO ios_notification_settings(installation_id,foreground_expires_at)
			VALUES(?1,CASE WHEN ?2 THEN (strftime('%Y-%m-%d %H:%M:%f', 'now', '+30 seconds') || '000000+00:00') END)
			ON CONFLICT (installation_id) DO UPDATE SET foreground_expires_at=excluded.foreground_expires_at`,
			id, foreground); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE ios_installations SET updated_at=utc_now() WHERE installation_id=?`, id); err != nil {
			return err
		}
		if !foreground {
			return nil
		}
		_, err := tx.ExecContext(ctx, `UPDATE ios_notifications SET status='suppressed',lease_expires_at=NULL
			WHERE installation_id=?1 AND status IN ('pending','sending')`, id)
		return err
	})
}

func (s *NotificationStore) IOSNotificationTarget(ctx context.Context, installationID, notificationID string) (notificationsdata.Target, error) {
	installationID = strings.ToLower(installationID)
	notificationID = strings.ToLower(notificationID)
	var target notificationsdata.Target
	err := s.Pool.QueryRowContext(ctx, `SELECT n.session_id,COALESCE(m.message_id,''),n.target_kind,COALESCE(n.feed_work_id,'') FROM ios_notifications n
 LEFT JOIN active_messages m USING(event_seq) JOIN active_sessions s ON s.session_id=n.session_id
		WHERE n.installation_id=?1 AND n.notification_id=?2 AND s.archived_at IS NULL`,
		installationID, notificationID).Scan(&target.SessionID, &target.MessageID, &target.TargetKind, &target.FeedRunID)
	return target, transaction.Missing(err)
}

func (s *NotificationStore) ClaimNotification(ctx context.Context, now time.Time) (notificationsdata.Delivery, bool, error) {
	var out notificationsdata.Delivery
	// No transaction is held during dispatch. The attempt number and lease
	// fence delayed completions from any owner overtaken by a restart.
	err := s.Pool.QueryRowContext(ctx, `WITH candidate AS (
		SELECT notification_id FROM ios_notifications
		WHERE status IN ('pending','sending') AND next_attempt_at<=?1
			AND (status='pending' OR lease_expires_at<=?1)
		ORDER BY next_attempt_at,created_at,notification_id LIMIT 1
	) UPDATE ios_notifications AS n SET
		status=CASE WHEN expires_at>?1 THEN 'sending' ELSE 'expired' END,
		attempt_count=attempt_count+1,lease_expires_at=CASE WHEN expires_at>?1 THEN ?2 END
	FROM candidate c WHERE c.notification_id=n.notification_id
	RETURNING notification_id,installation_id,attempt_count,expires_at,target_kind,new_count`, common.TimeBind(now), common.TimeBind(now.Add(20*time.Second))).
		Scan(&out.ID, &out.InstallationID, &out.Attempt, common.TimeInto(&out.ExpiresAt), &out.TargetKind, &out.NewCount)
	if errors.Is(err, sql.ErrNoRows) {
		return out, false, nil
	}
	return out, err == nil, err
}

func (s *NotificationStore) CompleteNotification(ctx context.Context, item notificationsdata.Delivery, tokenRevision int64, result notificationsdata.Outcome, now time.Time) error {
	return s.Write(ctx, func(tx *common.Tx) error {
		var installationID string
		// Suppression prevents recovery without discarding acceptance of an already prepared push.
		acceptedReceipt := result.Kind == notificationsdata.Accepted && tokenRevision > 0
		err := tx.QueryRowContext(ctx, `SELECT installation_id FROM ios_notifications
			WHERE notification_id=?1 AND attempt_count=?2
			AND (status='sending' OR (?3 AND status='suppressed')) `,
			item.ID, item.Attempt, acceptedReceipt).Scan(&installationID)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		status, next := "failed", now
		switch result.Kind {
		case notificationsdata.Accepted:
			status = "submitted"
		case notificationsdata.Suppressed:
			status = "suppressed"
		case notificationsdata.Retry:
			status, next = "pending", result.RetryAt
		case notificationsdata.InvalidToken:
			var invalidatedAt *time.Time
			if !result.InvalidatedAt.IsZero() {
				invalidatedAt = &result.InvalidatedAt
			}
			tag, err := tx.ExecContext(ctx, `UPDATE ios_notification_settings SET
				device_token=NULL,token_revision=token_revision+1
				WHERE installation_id=?1 AND token_revision=?2 AND device_token IS NOT NULL
					AND (?3 IS NULL OR token_updated_at<=?3)`, installationID, tokenRevision, common.TimeBind(invalidatedAt))
			if err != nil {
				return err
			}
			if common.Affected(tag) == 0 {
				// A rotation or a newer registration supersedes the provider's report.
				status, next = "pending", now.Add(5*time.Second)
			} else if _, err := tx.ExecContext(ctx, `UPDATE ios_notifications SET status='suppressed',lease_expires_at=NULL
				WHERE installation_id=?1 AND notification_id<>?2 AND status IN ('pending','sending')`, installationID, item.ID); err != nil {
				return err
			}
		}
		if status == "pending" {
			switch {
			case !next.Before(item.ExpiresAt):
				status = "expired"
			default:
				var permitted bool
				if err := tx.QueryRowContext(ctx, `SELECT (`+transaction.NotificationPermission+`)
					AND (p.foreground_expires_at IS NULL OR p.foreground_expires_at<=?2)
					FROM ios_notification_settings p WHERE installation_id=?1`, installationID, common.TimeBind(now)).
					Scan(&permitted); err != nil {
					return err
				}
				if !permitted {
					status = "suppressed"
				}
			}
		}
		_, err = tx.ExecContext(ctx, `UPDATE ios_notifications SET status=?2,lease_expires_at=NULL,next_attempt_at=?3,
			submitted_at=CASE WHEN ?2='submitted' THEN ?4 END
			WHERE notification_id=?1`, item.ID, status, common.TimeBind(next), common.TimeBind(now))
		return err
	})
}
