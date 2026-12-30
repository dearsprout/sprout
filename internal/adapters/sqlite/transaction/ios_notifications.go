package transaction

import (
	"context"
	"encoding/json"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	"time"
)

const NotificationPermission = `p.is_enabled AND p.os_authorization IN ('authorized','provisional','ephemeral')
	AND p.device_token IS NOT NULL`

func AppendNotifiableAssistantMessage(ctx context.Context, tx *common.Tx, sessionID, workID, text string, data json.RawMessage,
	messageID string, at time.Time) error {
	if messageID == "" {
		messageID = recorderr.NewID()
	}
	if err := AppendEventAt(ctx, tx, sessionID, workID, "message.created", text, "assistant", data, messageID, at); err != nil {
		return err
	}
	return NotifyAssistantMessage(ctx, tx, sessionID, messageID)
}

func NotifyAssistantMessage(ctx context.Context, tx *common.Tx, sessionID, messageID string) error {
	if err := EnqueueIOSNotifications(ctx, tx, sessionID, messageID); err != nil {
		return err
	}
	return enqueueWebPush(ctx, tx, sessionID, messageID)
}

func EnqueueIOSNotifications(ctx context.Context, tx *common.Tx, sessionID, messageID string) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO ios_notifications(installation_id,session_id,event_seq,expires_at)
		SELECT p.installation_id,se.session_id,m.event_seq,(strftime('%Y-%m-%d %H:%M:%f', 'now', '+30 minutes') || '000000+00:00')
		FROM active_messages m JOIN chat_events e USING(event_seq)
		JOIN active_session_events se USING(event_seq) JOIN active_sessions s USING(session_id)
		CROSS JOIN ios_notification_settings p
		WHERE se.session_id=?1 AND m.message_id=?2 AND m.role='assistant' AND e.visibility='visible'
		AND s.archived_at IS NULL AND (`+NotificationPermission+`)
		AND (p.foreground_expires_at IS NULL OR p.foreground_expires_at<=utc_now())
		ON CONFLICT (installation_id,event_seq) DO NOTHING`, sessionID, messageID)
	return err
}
