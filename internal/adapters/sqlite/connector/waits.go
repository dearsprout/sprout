package connector

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	setup "github.com/dearsprout/sprout/internal/features/setup/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	record "github.com/dearsprout/sprout/internal/shared/record"
)

func (s *ConnectorStore) WaitForConnector(ctx context.Context, w workdata.Work, id, name string) error {
	if !w.InteractiveChat() || strings.HasPrefix(id, setup.InstallWaitPrefix) && (!w.SetupText() || name != "") {
		return record.ErrInvalid
	}
	return s.Write(ctx, func(tx *common.Tx) error {
		agent, err := transaction.AssertLease(ctx, tx, w)
		if err != nil {
			return err
		}
		if agent != "root:"+w.SessionID {
			return record.ErrInvalid
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO connector_waits(work_id,connector_id,name,expires_at)
   VALUES(?,?,?,strftime('%Y-%m-%d %H:%M:%f','now','+30 minutes')||'000000+00:00')
   ON CONFLICT(work_id,connector_id) DO NOTHING`, w.ID, id, name)
		return err
	})
}

func (s *ConnectorStore) WaitingConnectors(ctx context.Context) ([]string, error) {
	rows, err := s.Pool.QueryContext(ctx, `SELECT DISTINCT CASE WHEN expires_at<=utc_now() THEN '' ELSE connector_id END FROM connector_waits
 WHERE expires_at<=utc_now() OR connector_id NOT GLOB ?`, setup.InstallWaitPrefix+"*")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	expired := false
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		if id == "" {
			expired = true
		} else {
			ids = append(ids, id)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if expired {
		_, err = s.Pool.ExecContext(ctx, "DELETE FROM connector_waits WHERE expires_at<=utc_now()")
	}
	return ids, err
}

func (s *ConnectorStore) PendingInstalls(ctx context.Context) ([]setup.InstallWait, error) {
	rows, err := s.Pool.QueryContext(ctx, `SELECT c.work_id,c.connector_id,c.name FROM connector_waits c
 JOIN active_work_items w USING(work_id)
 WHERE c.connector_id GLOB ? AND c.expires_at>utc_now()
 AND (c.name='' OR w.status IN ('completed','failed','cancelled'))`, setup.InstallWaitPrefix+"*")
	if err != nil {
		return nil, err
	}
	return common.CollectRows(rows, func(row common.Scanner) (setup.InstallWait, error) {
		var v setup.InstallWait
		var id, raw string
		if err := row.Scan(&v.WorkID, &id, &raw); err != nil {
			return v, err
		}
		v.ItemID = strings.TrimPrefix(id, setup.InstallWaitPrefix)
		if raw != "" {
			if err := json.Unmarshal([]byte(raw), &v.Result); err != nil {
				return v, err
			}
		}
		return v, nil
	})
}

func (s *ConnectorStore) ResumeConnectorChats(ctx context.Context, id string) error {
	if strings.HasPrefix(id, setup.InstallWaitPrefix) {
		return record.ErrInvalid
	}
	return s.resumeChats(ctx, id, "", "")
}

func (s *ConnectorStore) ResumeInstallChat(ctx context.Context, wait setup.InstallWait) error {
	result := wait.Result
	if wait.WorkID == "" || wait.ItemID == "" || result.Item != wait.ItemID ||
		(result.State != "installed" && result.State != "ready" && (result.State != "failed" || result.Reason == "")) {
		return record.ErrInvalid
	}
	raw, err := json.Marshal(result)
	if err != nil {
		return err
	}
	return s.resumeChats(ctx, setup.InstallWaitPrefix+wait.ItemID, wait.WorkID, string(raw))
}

// Test publication, source message, expiry and any intervening user input
// under the same write lock that consumes the wait and enqueues the follow-up.
func (s *ConnectorStore) resumeChats(ctx context.Context, id, workID, result string) error {
	return s.Write(ctx, func(tx *common.Tx) error {
		var ref chatdata.Card
		if workID == "" {
			ref = chatdata.WaitCard(id, "")
		} else {
			// Card titles and installation facts occupy the same private wait payload.
			// A later retry or restart cannot overwrite an observed terminal result.
			if _, err := tx.ExecContext(ctx, `UPDATE connector_waits SET name=?
      WHERE work_id=? AND connector_id=? AND name='' AND expires_at>utc_now()`, result, workID, id); err != nil {
				return err
			}
		}
		rows, err := tx.QueryContext(ctx, `SELECT c.work_id,c.name,x.input_message_id FROM connector_waits c
  JOIN active_work_items w USING(work_id) JOIN work_executions x USING(work_id)
  JOIN active_sessions a ON a.session_id=w.session_id
  JOIN active_messages m ON m.message_id=x.input_message_id
  WHERE c.connector_id=?1 AND (?2='' OR c.work_id=?2) AND c.expires_at>utc_now() AND w.status='completed' AND w.kind='chat' AND a.archived_at IS NULL
  AND NOT EXISTS(SELECT 1 FROM active_session_events se JOIN active_messages newer USING(event_seq)
   WHERE se.session_id=w.session_id AND newer.role='user' AND newer.event_seq>m.event_seq)
  AND NOT EXISTS(SELECT 1 FROM work_inputs i WHERE i.work_id=c.work_id)
  AND (?2<>'' OR EXISTS(SELECT 1 FROM active_message_parts r JOIN chat_events event USING(event_seq)
   WHERE r.session_id=w.session_id AND event.payload_json->>'workId'=w.work_id
   AND EXISTS(SELECT 1 FROM json_each(r.cards_json) link WHERE link.value->>'kind'=?3 AND link.value->>'id'=?4)))`, id, workID, ref.Kind, ref.ID)
		if err != nil {
			return err
		}
		defer rows.Close()
		type waiting struct{ work, name, input string }
		var ready []waiting
		for rows.Next() {
			var v waiting
			if err := rows.Scan(&v.work, &v.name, &v.input); err != nil {
				return err
			}
			ready = append(ready, v)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		for _, v := range ready {
			parent, err := transaction.ResumeWork(ctx, tx, tx.QueryRowContext(ctx, transaction.WorkSelect+" WHERE w.work_id=?", v.work))
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
			if err != nil {
				return err
			}
			if !parent.InteractiveChat() {
				continue
			}
			if workID != "" {
				v.name = setup.InstallWaitPrefix + v.name
			} else if ref.Kind == "model_setup" {
				v.name = chatdata.ModelWaitPrefix + v.name
				if _, err := tx.ExecContext(ctx, "DELETE FROM connector_waits WHERE work_id=? AND connector_id LIKE 'model:%'", v.work); err != nil {
					return err
				}
			}
			next := workdata.Submission{ID: record.NewID(), Kind: workdata.KindChat, SessionID: parent.SessionID, ParentID: parent.ID,
				Model: parent.Model, DeviceBinding: workdata.DeviceBinding{InstallationID: parent.InstallationID}, Text: parent.Text, ConnectorContinuation: v.name,
				Attachments: parent.Attachments, FeedPostID: parent.FeedPostID, ReplyTo: parent.ReplyTo, StickerID: parent.StickerID, GoalReference: parent.GoalReference}
			if err := transaction.Submit(ctx, tx, next, &workdata.Work{}); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, "UPDATE work_executions SET input_message_id=? WHERE work_id=?", v.input, next.ID); err != nil {
				return err
			}
		}
		// Completed waits whose source has since changed are discarded too.
		_, err = tx.ExecContext(ctx, `DELETE FROM connector_waits WHERE connector_id=?1 AND (?2='' OR work_id=?2) AND work_id IN
   (SELECT work_id FROM active_work_items WHERE status IN ('completed','failed','cancelled'))`, id, workID)
		return err
	})
}
