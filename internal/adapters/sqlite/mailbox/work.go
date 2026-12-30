package mailbox

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	mb "github.com/dearsprout/sprout/internal/features/mailbox/contract"
	work "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/shared/record"
)

// Limit admission, not reception. A pending approval serializes its own
// thread without holding a worker or preventing other threads from running.
func (s *MailboxStore) AdvanceMailbox(ctx context.Context, now time.Time, limit int, recoverSends bool) (bool, error) {
	active, err := common.ScanScalar[bool](s.Pool.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM mailbox_settings)"))
	if err != nil || !active {
		return false, err
	}
	var more bool
	err = s.Write(ctx, func(tx *common.Tx) error {
		if recoverSends {
			if err := expire(ctx, tx, "reply_status='sending'", "unknown", mb.ErrUnknown.Error(), now); err != nil {
				return err
			}
		}
		if err := expire(ctx, tx, "status='waiting_approval' AND expires_at<=?3", "expired", "发信确认已超时，未发送", now); err != nil {
			return err
		}
		var id, thread, session, instruction string
		err := tx.QueryRowContext(ctx, `SELECT m.mail_message_id,m.thread_id,t.session_id,m.instruction FROM mailbox_messages m JOIN mailbox_threads t ON t.thread_id=m.thread_id
 JOIN mailbox_settings a ON a.status<>'paused' AND a.error_code<>'auth_failed'
 WHERE m.source='owner' AND m.status='received' AND m.sender IN (SELECT value FROM json_each(a.settings_json,'$.ownerAddresses'))
 AND NOT EXISTS(SELECT 1 FROM mailbox_messages busy WHERE busy.thread_id=m.thread_id AND (busy.status IN ('working','waiting_approval') OR busy.reply_status='sending'))
 AND (SELECT count(*) FROM mailbox_runs WHERE started_at>?)<? ORDER BY m.message_seq LIMIT 1`, common.TimeBind(now.Add(-time.Hour)), limit).Scan(&id, &thread, &session, &instruction)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		in := work.Submission{ID: record.NewID(), Kind: mb.Kind, SessionID: session, Text: instruction, BackgroundSilent: true, Scheduled: true}
		var item work.Work
		if err = transaction.Submit(ctx, tx, in, &item); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO mailbox_runs(work_id,mail_message_id,started_at) VALUES(?,?,?)`, item.ID, id, common.TimeBind(now)); err != nil {
			return err
		}
		if err = checked(tx.ExecContext(ctx, `UPDATE mailbox_messages SET work_id=?,status='working' WHERE mail_message_id=? AND status='received'`, item.ID, id)); err != nil {
			return err
		}
		more = true
		return transaction.MailboxEvent(ctx, tx, thread)
	})
	return more, err
}
func expire(ctx context.Context, tx *common.Tx, where, status, reason string, now time.Time) error {
	args := []any{status, reason}
	if status == "expired" {
		args = append(args, common.TimeBind(now))
	}
	rows, err := tx.QueryContext(ctx, `UPDATE mailbox_messages SET reply_status=?1,status='failed',reason=?2 WHERE `+where+` RETURNING thread_id`, args...)
	if err != nil {
		return err
	}
	ids, err := common.CollectRows(rows, common.ScanScalar[string])
	if err != nil {
		return err
	}
	for _, id := range ids {
		if err = transaction.MailboxEvent(ctx, tx, id); err != nil {
			return err
		}
	}
	return nil
}

func (s *MailboxStore) MailContext(ctx context.Context, w work.Work) (mb.Context, error) {
	var out mb.Context
	var seq int64
	var thread string
	m := &out.Message
	err := s.Pool.QueryRowContext(ctx, `SELECT m.message_seq,m.thread_id,m.mail_message_id,coalesce(m.internet_message_id,''),m.sender,m.subject,m.body,m.attachments_json FROM mailbox_messages m JOIN mailbox_threads t ON m.thread_id=t.thread_id
 JOIN mailbox_settings a ON m.sender IN (SELECT value FROM json_each(a.settings_json,'$.ownerAddresses'))
 WHERE m.work_id=? AND t.session_id=? AND m.source='owner' AND m.status='working'`, w.ID, w.SessionID).Scan(&seq, &thread, &m.ID, &m.MessageID, &m.From, &m.Subject, &m.Body, common.JsonInto(&m.Attachments))
	if err != nil {
		return out, err
	}
	rows, err := s.Pool.QueryContext(ctx, `SELECT instruction,result FROM mailbox_messages WHERE thread_id=? AND message_seq<? AND source='owner' AND result<>'' ORDER BY message_seq DESC LIMIT 8`, thread, seq)
	if err != nil {
		return out, err
	}
	out.Prior, err = common.CollectRows(rows, func(row common.Scanner) (mb.MailboxMessage, error) {
		var m mb.MailboxMessage
		err := row.Scan(&m.Body, &m.Result)
		return m, err
	})
	slices.Reverse(out.Prior)
	return out, err
}

func (s *MailboxStore) FinishMailbox(ctx context.Context, w work.Work, out mb.Outcome) error {
	ctx, err := transaction.FreshScheduledReads(ctx, s.DB, w)
	if err != nil {
		return err
	}
	return s.Write(ctx, func(tx *common.Tx) error {
		agent, err := transaction.AssertLease(ctx, tx, w)
		if err != nil {
			return err
		}
		_, current, err := transaction.ScheduledReadSignature(ctx, tx, w.SessionID, w.ID, "")
		if err != nil {
			return err
		}
		if !current {
			if err = transaction.Terminalize(ctx, tx, w.ID, agent, "failed", "", "connector authorization changed"); err != nil {
				return err
			}
			return transaction.MailboxFailure(ctx, tx, w.ID)
		}
		var thread string
		var settings mb.MailboxSettings
		var sender, messageID, id string
		if err = tx.QueryRowContext(ctx, `SELECT thread_id,settings_json,sender,coalesce(internet_message_id,''),mail_message_id FROM mailbox_messages,mailbox_settings WHERE work_id=? AND mailbox_messages.status='working' AND source='owner'`, w.ID).Scan(&thread, common.JsonInto(&settings), &sender, &messageID, &id); err != nil {
			return err
		}
		if err = transaction.Terminalize(ctx, tx, w.ID, agent, "completed", out.Result, ""); err != nil {
			return err
		}
		if !slices.Contains(settings.OwnerAddresses, sender) {
			_, err = tx.ExecContext(ctx, "UPDATE mailbox_messages SET status='skipped',reason='本人地址已移除' WHERE mail_message_id=?", id)
		} else {
			text := out.Result
			if d := out.Draft; d != nil {
				if messageID == "" || d.InReplyTo != messageID || d.MessageID != id || sender != d.To {
					return mb.ErrStale
				}
				d.From = settings.Address
				d.Revision = d.Seal()
				_, err = tx.ExecContext(ctx, `UPDATE mailbox_messages SET status='waiting_approval',result=?,draft_json=?,approval_id=?,expires_at=?,reply_status='pending' WHERE mail_message_id=?`, out.Result, common.JsonBind(d), d.ID, common.TimeBind(d.ExpiresAt), id)
				text += "\n邮件回复待确认，请打开往来查看。"
			} else {
				_, err = tx.ExecContext(ctx, `UPDATE mailbox_messages SET status='done',result=? WHERE mail_message_id=?`, out.Result, id)
			}
			if err == nil {
				err = transaction.MailboxNotification(ctx, tx, thread, text)
			}
		}
		if err != nil {
			return err
		}
		return transaction.MailboxEvent(ctx, tx, thread)
	})
}

func (s *MailboxStore) Consume(ctx context.Context, thread, id string, in mb.MailboxDecision, a mb.Account, now time.Time) (mb.Reply, error) {
	var r mb.Reply
	err := s.Write(ctx, func(tx *common.Tx) error {
		var sender, target, message string
		var live mb.MailboxSettings
		err := tx.QueryRowContext(ctx, `SELECT m.draft_json,m.references_json,m.sender,m.internet_message_id,m.mail_message_id,a.settings_json FROM mailbox_messages m,mailbox_settings a
 WHERE m.thread_id=? AND m.approval_id=? AND m.status='waiting_approval' AND m.source='owner' AND m.reply_status='pending' AND m.expires_at>? AND a.settings_token=? AND a.credential_key=?`, thread, id, common.TimeBind(now), a.Version, a.Key).Scan(common.JsonInto(&r.MailboxApproval), common.JsonInto(&r.References), &sender, &target, &message, common.JsonInto(&live))
		if errors.Is(err, sql.ErrNoRows) {
			return mb.ErrStale
		}
		if err != nil {
			return err
		}
		if r.ID != id || r.MessageID != message || r.Revision != in.Revision || r.Seal() != in.Revision || r.From != live.Address || r.To != sender || r.InReplyTo != target || !slices.Contains(live.OwnerAddresses, r.To) || !r.ExpiresAt.After(now) {
			return mb.ErrStale
		}
		status, reply, reason := "working", "sending", ""
		switch in.Decision {
		case "deny":
			status, reply, reason = "done", "denied", "已拒绝发送回复"
		case "allow_once":
		default:
			return record.ErrInvalid
		}
		if err = checked(tx.ExecContext(ctx, `UPDATE mailbox_messages SET status=?,reply_status=?,reason=? WHERE approval_id=? AND reply_status='pending'`, status, reply, reason, id)); err != nil {
			return err
		}
		return transaction.MailboxEvent(ctx, tx, thread)
	})
	return r, err
}
func (s *MailboxStore) Sent(ctx context.Context, id, status, reason string) error {
	return s.Write(ctx, func(tx *common.Tx) error {
		var thread string
		// More mail can arrive while a reply awaits confirmation. Capture
		// the latest inbound sequence at SMTP success without moving the row.
		err := tx.QueryRowContext(ctx, `UPDATE mailbox_messages AS m SET
 status=CASE WHEN ?1='sent' THEN 'done' ELSE 'failed' END,reply_status=?1,reason=?2,is_retryable=(?1='failed'),
 draft_json=CASE WHEN ?1='sent' THEN json_set(draft_json,'$.sentAt',utc_now(),'$.sentAfterSeq',
   (SELECT max(message_seq) FROM mailbox_messages WHERE thread_id=m.thread_id)) ELSE draft_json END
 WHERE approval_id=?3 AND reply_status='sending' RETURNING thread_id`, status, reason, id).Scan(&thread)
		if err != nil {
			return err
		}
		return transaction.MailboxEvent(ctx, tx, thread)
	})
}
