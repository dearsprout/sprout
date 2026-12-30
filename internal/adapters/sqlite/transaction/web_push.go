package transaction

import (
	"context"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
)

func enqueueWebPush(ctx context.Context, tx *common.Tx, sessionID, messageID string) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO web_push_deliveries(subscription_id,session_id,event_seq,expires_at)
		SELECT p.subscription_id,se.session_id,m.event_seq,(strftime('%Y-%m-%d %H:%M:%f','now','+30 minutes') || '000000+00:00')
		FROM active_messages m JOIN chat_events e USING(event_seq)
		JOIN active_session_events se USING(event_seq) JOIN active_sessions s USING(session_id)
		CROSS JOIN web_push_subscriptions p
		WHERE se.session_id=?1 AND m.message_id=?2 AND m.role='assistant' AND e.visibility='visible'
		AND s.archived_at IS NULL AND p.is_enabled
		ON CONFLICT(subscription_id,event_seq) DO NOTHING`, sessionID, messageID)
	return err
}
