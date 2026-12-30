package mailbox

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	mb "github.com/dearsprout/sprout/internal/features/mailbox/contract"
	"github.com/dearsprout/sprout/internal/shared/record"
)

type MailboxStore struct {
	*common.DB
	Purge func(context.Context, *common.Tx, string) error
}

// The verification address is not an owner until verification succeeds.
type settings struct {
	mb.MailboxSettings
	HumanEmail string `json:"humanEmail,omitempty"`
	SenderName string `json:"senderName,omitempty"`
}

func (s *MailboxStore) Account(ctx context.Context) (mb.Account, error) {
	var a mb.Account
	var config settings
	err := s.Pool.QueryRowContext(ctx, `SELECT settings_json,credential_key,settings_token,status,delivery_status,error_code,uid_validity,next_uid,synced_at FROM mailbox_settings`).Scan(common.JsonInto(&config), &a.Key, &a.Version, &a.State, &a.Delivery, &a.ErrorCode, &a.Validity, &a.Next, common.NullableTimeInto(&a.LastSyncedAt))
	a.MailboxSettings, a.HumanEmail, a.SenderName = config.MailboxSettings, config.HumanEmail, config.SenderName
	if errors.Is(err, sql.ErrNoRows) {
		return a, nil
	}
	return a, err
}
func checked(res sql.Result, err error) error {
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err == nil && n != 1 {
		return mb.ErrStale
	}
	return err
}
func (s *MailboxStore) Configure(ctx context.Context, previous string, a mb.Account) error {
	config := common.JsonBind(settings{MailboxSettings: a.MailboxSettings, HumanEmail: a.HumanEmail, SenderName: a.SenderName})
	return s.Write(ctx, func(tx *common.Tx) error {
		if previous == "" {
			if err := checked(tx.ExecContext(ctx, `INSERT INTO mailbox_settings(singleton,settings_json,credential_key,settings_token,status,uid_validity,next_uid)
 VALUES(1,?,?,?,?,?,?) ON CONFLICT DO NOTHING`, config, a.Key, a.Version, a.State, a.Validity, a.Next)); err != nil {
				return err
			}
		} else {
			if err := checked(tx.ExecContext(ctx, `UPDATE mailbox_settings SET settings_json=?,credential_key=?,settings_token=?,status=?,error_code=? WHERE settings_token=?`, config, a.Key, a.Version, a.State, a.ErrorCode, previous)); err != nil {
				return err
			}
			// Removing an owner invalidates unconsumed replies and queued instructions.
			if _, err := tx.ExecContext(ctx, `UPDATE mailbox_messages SET status='skipped',reason='本人地址已移除',is_retryable=0,
 reply_status=CASE WHEN status='waiting_approval' THEN 'revoked' ELSE reply_status END
 WHERE source='owner' AND (status IN ('received','waiting_approval') OR is_retryable=1) AND sender NOT IN (SELECT value FROM json_each(?))`, common.JsonArray(a.OwnerAddresses)); err != nil {
				return err
			}
		}
		return transaction.MailboxEvent(ctx, tx, "")
	})
}

func (s *MailboxStore) SetSenderName(ctx context.Context, version, name string) error {
	return s.Write(ctx, func(tx *common.Tx) error {
		if err := checked(tx.ExecContext(ctx, `UPDATE mailbox_settings
 SET settings_json=json_patch(settings_json,json_object('senderName',nullif(?,''))) WHERE settings_token=?`, name, version)); err != nil {
			return err
		}
		return transaction.MailboxEvent(ctx, tx, "")
	})
}

func (s *MailboxStore) ClearMailbox(ctx context.Context) error {
	return s.Write(ctx, func(tx *common.Tx) error {
		var sessions []string
		if err := tx.QueryRowContext(ctx, "SELECT json_group_array(session_id) FROM mailbox_threads").Scan(common.JsonInto(&sessions)); err != nil {
			return err
		}
		for _, id := range sessions {
			if err := s.Purge(ctx, tx, id); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM mailbox_settings"); err != nil {
			return err
		}
		return transaction.MailboxEvent(ctx, tx, "")
	})
}

func (s *MailboxStore) SyncMailbox(ctx context.Context, a mb.Account, in *mb.Incoming) error {
	return s.Write(ctx, func(tx *common.Tx) error {
		if in == nil {
			if err := checked(tx.ExecContext(ctx, `UPDATE mailbox_settings SET status=?,error_code=?,delivery_status=?,synced_at=?,uid_validity=?,next_uid=? WHERE settings_token=? AND (uid_validity<>? OR next_uid<=?)`, a.State, a.ErrorCode, a.Delivery, common.TimeBind(a.LastSyncedAt), a.Validity, a.Next, a.Version, a.Validity, a.Next)); err != nil {
				return err
			}
			return transaction.MailboxEvent(ctx, tx, "")
		}
		if in.UID+1 != a.Next {
			return record.ErrInvalid
		}
		if err := checked(tx.ExecContext(ctx, `UPDATE mailbox_settings SET next_uid=? WHERE settings_token=? AND uid_validity=? AND next_uid<=?`, a.Next, a.Version, a.Validity, in.UID)); err != nil {
			return err
		}
		var exists bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM mailbox_messages WHERE (uid_validity=? AND uid=?) OR internet_message_id=?)`, a.Validity, in.UID, in.MessageID).Scan(&exists); err != nil || exists {
			return err
		}
		ids := append(append([]string{}, in.References...), in.MessageID)
		var thread string
		err := tx.QueryRowContext(ctx, `SELECT t.thread_id FROM json_each(?) j JOIN mailbox_message_links t ON t.internet_message_id=j.value ORDER BY j.key DESC LIMIT 1`, common.JsonArray(ids)).Scan(&thread)
		if errors.Is(err, sql.ErrNoRows) {
			thread = record.NewID()
			if _, err = tx.ExecContext(ctx, "INSERT INTO sessions(session_id) VALUES(?)", "mailbox:"+thread); err != nil {
				return err
			}
			if _, err = tx.ExecContext(ctx, "INSERT INTO mailbox_threads(thread_id,session_id) VALUES(?,?)", thread, "mailbox:"+thread); err != nil {
				return err
			}
		} else if err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `INSERT OR IGNORE INTO mailbox_message_links(internet_message_id,thread_id) SELECT value,? FROM json_each(?) WHERE value<>''`, thread, common.JsonArray(ids)); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO mailbox_messages(mail_message_id,thread_id,uid_validity,uid,internet_message_id,references_json,sender,subject,received_at,snippet,body,attachments_json,instruction,source,status,reason)
 VALUES(?,?,?,?,NULLIF(?,''),?,?,?,?,?,?,?,?,?,?,?)`, in.ID, thread, a.Validity, in.UID, in.MessageID, common.JsonArray(in.References), in.From, in.Subject, common.TimeBind(in.ReceivedAt), in.Snippet, in.Body, common.JsonArray(in.Attachments), in.Outer, in.Source, in.Status, in.Reason)
		if err != nil {
			return err
		}
		return transaction.MailboxEvent(ctx, tx, thread)
	})
}
func (s *MailboxStore) Threads(ctx context.Context, cursor string, limit int) (mb.MailboxPage, error) {
	out := mb.MailboxPage{Items: []mb.MailboxSummary{}}
	var before int64
	if cursor != "" {
		n, err := strconv.ParseInt(cursor, 10, 64)
		if err != nil || n <= 0 {
			return out, record.ErrInvalid
		}
		before = n
	}
	if limit < 1 || limit > 100 {
		return out, record.ErrInvalid
	}
	rows, err := s.Pool.QueryContext(ctx, `WITH latest AS (
 SELECT max(message_seq) message_seq FROM mailbox_messages GROUP BY thread_id
 HAVING ?1=0 OR max(message_seq)<?1 ORDER BY message_seq DESC LIMIT ?2)
 SELECT m.thread_id,m.subject,m.sender,r.message_seq IS NOT NULL,coalesce(r.draft_json->>'body',m.snippet),
 coalesce(r.draft_json->>'sentAt',w.updated_at,m.received_at),m.source,
 coalesce((SELECT status FROM mailbox_messages p WHERE p.thread_id=m.thread_id AND p.status IN ('waiting_approval','working') ORDER BY status LIMIT 1),m.status),
 m.reason,m.message_seq FROM latest JOIN mailbox_messages m USING(message_seq)
 LEFT JOIN mailbox_messages r ON r.message_seq=(
   SELECT p.message_seq FROM mailbox_messages p WHERE p.thread_id=m.thread_id AND p.reply_status='sent'
   AND coalesce(p.draft_json->>'sentAfterSeq',p.message_seq)=m.message_seq ORDER BY p.draft_json->>'sentAt' DESC LIMIT 1)
 LEFT JOIN active_work_items w ON w.work_id=r.work_id
 ORDER BY m.message_seq DESC`, before, limit+1)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	var seq int64
	for rows.Next() {
		if len(out.Items) == limit {
			out.NextCursor = strconv.FormatInt(seq, 10)
			break
		}
		var v mb.MailboxSummary
		if err := rows.Scan(&v.ID, &v.Subject, &v.Counterpart, &v.Outgoing, &v.Snippet, common.TimeInto(&v.ReceivedAt), &v.Source, &v.Status, &v.Reason, &seq); err != nil {
			return out, err
		}
		if v.Outgoing {
			v.Snippet = mb.Snippet(v.Snippet)
		}
		out.Items = append(out.Items, v)
	}
	return out, rows.Err()
}
func (s *MailboxStore) Thread(ctx context.Context, id string) (mb.MailboxThread, error) {
	out := mb.MailboxThread{ID: id, Messages: []mb.MailboxMessage{}, PendingApprovals: []mb.MailboxApproval{}}
	rows, err := s.Pool.QueryContext(ctx, `SELECT mail_message_id,coalesce(internet_message_id,''),sender,subject,received_at,body,attachments_json,source,status,reason,result,is_retryable,reply_status,coalesce(draft_json,'{}') FROM mailbox_messages WHERE thread_id=? ORDER BY message_seq`, id)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var v mb.MailboxMessage
		var d mb.MailboxApproval
		if err := rows.Scan(&v.ID, &v.MessageID, &v.From, &v.Subject, common.TimeInto(&v.ReceivedAt), &v.Body, common.JsonInto(&v.Attachments), &v.Source, &v.Status, &v.Reason, &v.Result, &v.Retryable, &v.ReplyStatus, common.JsonInto(&d)); err != nil {
			return out, err
		}
		if v.Status == "waiting_approval" && time.Now().Before(d.ExpiresAt) {
			out.PendingApprovals = append(out.PendingApprovals, d)
		}
		v.ReplyBody = d.Body
		out.Messages = append(out.Messages, v)
	}
	if err := rows.Err(); err != nil {
		return out, err
	}
	if len(out.Messages) == 0 {
		return out, record.ErrNotFound
	}
	return out, nil
}
func (s *MailboxStore) Retry(ctx context.Context, thread, id string) error {
	return s.Write(ctx, func(tx *common.Tx) error {
		// A confirmed SMTP failure may only create a new one-shot approval.
		// Never reuse a consumed decision or rerun the original work for a reply.
		var draft mb.MailboxApproval
		err := tx.QueryRowContext(ctx, `SELECT m.draft_json FROM mailbox_messages m JOIN mailbox_settings a
 ON m.sender IN (SELECT value FROM json_each(a.settings_json,'$.ownerAddresses'))
 WHERE m.thread_id=? AND m.mail_message_id=? AND m.source='owner' AND m.status='failed' AND m.is_retryable=1 AND m.reply_status='failed'
 AND NOT EXISTS(SELECT 1 FROM mailbox_messages WHERE thread_id=m.thread_id AND status IN ('working','waiting_approval'))`, thread, id).Scan(common.JsonInto(&draft))
		if err == nil {
			if draft.Seal() != draft.Revision || draft.MessageID != id {
				return mb.ErrStale
			}
			draft.ID, draft.ExpiresAt = record.NewID(), time.Now().UTC().Add(mb.ApprovalTTL)
			draft.Revision = draft.Seal()
			if err = checked(tx.ExecContext(ctx, `UPDATE mailbox_messages SET status='waiting_approval',reply_status='pending',
 reason='',is_retryable=0,draft_json=?,approval_id=?,expires_at=? WHERE mail_message_id=?`, common.JsonBind(draft), draft.ID, common.TimeBind(draft.ExpiresAt), id)); err != nil {
				return err
			}
			return transaction.MailboxEvent(ctx, tx, thread)
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if err := checked(tx.ExecContext(ctx, `UPDATE mailbox_messages SET status='received',reason='',is_retryable=0,work_id=NULL
 WHERE thread_id=? AND mail_message_id=? AND status='failed' AND is_retryable=1 AND source='owner' AND reply_status=''`, thread, id)); err != nil {
			return err
		}
		return transaction.MailboxEvent(ctx, tx, thread)
	})
}
