package transaction

import (
	"context"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	chat "github.com/dearsprout/sprout/internal/features/chat/contract"
)

// The reference is host-owned. It is recorded both in history and the
// replayable message event, then sent through the normal push outboxes.
func MailboxNotification(ctx context.Context, tx *common.Tx, thread, text string) error {
	sid, err := common.ScanScalar[string](tx.QueryRowContext(ctx, "SELECT session_id FROM active_session_settings WHERE is_primary"))
	if err != nil {
		return err
	}
	id, err := AppendCardMessage(ctx, tx, sid, "", chat.Message{Role: "assistant", Text: text, Cards: []chat.Card{{Kind: "mail_thread", ID: thread, Title: "查看邮件往来"}}})
	if err != nil {
		return err
	}
	return NotifyAssistantMessage(ctx, tx, sid, id)
}

func MailboxEvent(ctx context.Context, tx *common.Tx, thread string) error {
	kind := "mailbox.updated"
	if thread != "" {
		kind = "mailbox.thread_updated"
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO activity_events(session_id,payload_json)
 SELECT session_id,json_object('kind',?1,'mail_thread_id',?2) FROM active_session_settings WHERE is_primary`, kind, thread)
	return err
}
func MailboxFailure(ctx context.Context, tx *common.Tx, work string) error {
	var thread string
	if err := tx.QueryRowContext(ctx, `UPDATE mailbox_messages SET status='failed',reason='处理未完成，可重试',is_retryable=1 WHERE work_id=? AND status='working' RETURNING thread_id`, work).Scan(&thread); err != nil {
		return err
	}
	return MailboxEvent(ctx, tx, thread)
}
