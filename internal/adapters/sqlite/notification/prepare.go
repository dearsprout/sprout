package notification

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	deliverydata "github.com/dearsprout/sprout/internal/features/delivery/contract"
	notificationsdata "github.com/dearsprout/sprout/internal/features/notifications/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
)

func (s *NotificationStore) PrepareNotification(ctx context.Context, row notificationsdata.Delivery, now time.Time) (notificationsdata.Prepared, bool, error) {
	const source = `SELECT p.device_token AS token,p.token_revision AS revision,n.session_id,n.event_seq,NULL AS approval_id,n.feed_work_id
		FROM ios_notifications n JOIN ios_notification_settings p USING(installation_id)
		WHERE n.notification_id=?1 AND n.attempt_count=?2 AND n.status='sending' AND n.lease_expires_at>?3 AND n.expires_at>?3
			AND (` + transaction.NotificationPermission + `) AND (p.foreground_expires_at IS NULL OR p.foreground_expires_at<=?3)`
	return s.prepareNotification(ctx, row, now, source)
}

func (s *NotificationStore) PrepareWebPush(ctx context.Context, row notificationsdata.Delivery, now time.Time) (notificationsdata.Prepared, bool, error) {
	const source = `SELECT p.subscription_json AS token,p.revision,n.session_id,n.event_seq,n.approval_id,n.feed_work_id
		FROM web_push_deliveries n JOIN web_push_subscriptions p ON p.subscription_id=n.subscription_id
		WHERE n.notification_id=?1 AND n.attempt_count=?2 AND n.is_finished=0 AND n.lease_expires_at>?3 AND n.expires_at>?3
			AND p.is_enabled`
	return s.prepareNotification(ctx, row, now, source)
}

// Resolve the destination and visible content in one snapshot per attempt.
// Only attachment and card types are needed, never their names or URLs.
func (s *NotificationStore) prepareNotification(ctx context.Context, row notificationsdata.Delivery, now time.Time, source string) (notificationsdata.Prepared, bool, error) {
	var out notificationsdata.Prepared
	content := &out.Content
	var settings []byte
	err := s.Pool.QueryRowContext(ctx, `WITH n AS (`+source+`)
		SELECT n.token,n.revision,c.is_primary,c.title,
			CASE WHEN instr(mr.cards_json,'"sticker"') THEN m.body ELSE COALESCE(re.payload_json->>'$.data.text',m.body,'') END,COALESCE(mr.cards_json->>'$[0].kind',''),
			COALESCE((SELECT a.media_type FROM active_message_artifacts ma JOIN active_artifacts a USING(session_id,artifact_id)
				WHERE ma.session_id=n.session_id AND ma.event_seq=n.event_seq AND a.deleted_at IS NULL ORDER BY ma.position LIMIT 1),''),
			n.approval_id IS NOT NULL,COALESCE(f.title,''),CASE WHEN n.feed_work_id IS NOT NULL THEN c.settings_json END
		FROM n JOIN active_sessions s USING(session_id) JOIN active_session_settings c USING(session_id)
		LEFT JOIN active_messages m USING(event_seq) LEFT JOIN chat_events e USING(event_seq)
		LEFT JOIN run_events re USING(event_seq)
		LEFT JOIN active_message_parts mr ON mr.event_seq=n.event_seq AND mr.session_id=n.session_id
		LEFT JOIN active_feed_posts f ON f.feed_work_id=n.feed_work_id AND f.position=0
		WHERE s.archived_at IS NULL AND (
			(n.event_seq IS NOT NULL AND m.role='assistant' AND e.visibility='visible' AND e.is_display_text_ready
				AND e.kind='message' AND e.event_name='message.created' AND e.transcript_surface='main_chat')
			OR EXISTS(SELECT 1 FROM active_approvals a WHERE a.approval_id=n.approval_id AND a.session_id=n.session_id
				AND a.status='pending' AND a.expires_at>?3)
			OR (n.feed_work_id IS NOT NULL AND (SELECT is_edition_notification_enabled FROM feed_schedule WHERE singleton))
		)`, row.ID, row.Attempt, common.TimeBind(now)).Scan(&out.Token, &out.Revision, &content.Primary, &content.SessionTitle,
		&content.Text, &content.ReferenceKind, &content.MediaType, &content.Approval, &content.Headline, &settings)
	if errors.Is(err, sql.ErrNoRows) {
		return notificationsdata.Prepared{}, false, nil
	}
	if err != nil {
		return notificationsdata.Prepared{}, false, err
	}
	if row.TargetKind == "feed" {
		var prefs workdata.Settings
		if err := json.Unmarshal(settings, &prefs); err != nil {
			return notificationsdata.Prepared{}, false, err
		}
		if deliverydata.Quiet(prefs, now) {
			return notificationsdata.Prepared{}, false, nil
		}
	}
	return out, true, nil
}
