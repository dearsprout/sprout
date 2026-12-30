package activity

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	activitydata "github.com/dearsprout/sprout/internal/features/activity/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

type activityCursor struct {
	Version      int    `json:"v"`
	Thread       string `json:"t,omitempty"`
	Capabilities string `json:"c,omitempty"`
	Before       int64  `json:"b,omitempty"`
	Head         int64  `json:"h,omitempty"`
	Time         string `json:"at,omitempty"`
	ID           string `json:"id,omitempty"`
}

func (c activityCursor) encode() string {
	b, _ := json.Marshal(c)
	return base64.RawURLEncoding.EncodeToString(b)
}

func decodeActivityCursor(raw, id, caps string) (activityCursor, error) {
	var c activityCursor
	if len(raw) > 2048 {
		return c, recorderr.ErrInvalid
	}
	b, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return c, recorderr.ErrInvalid
	}
	if err = json.Unmarshal(b, &c); err != nil || c.Version != 1 || c.Thread != id || c.Capabilities != caps {
		return c, recorderr.ErrInvalid
	}
	return c, nil
}

func activityLimit(n, def, max int) (int, error) {
	if n == 0 {
		return def, nil
	}
	if n < 1 || n > max {
		return 0, recorderr.ErrInvalid
	}
	return n, nil
}

func (s *ActivityStore) activityRead(ctx context.Context, fn func(*common.Tx) error) error {
	tx, err := s.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

func activityThreadSeq(ctx context.Context, tx *common.Tx, id string) (int64, error) {
	seq, err := common.ScanScalar[int64](tx.QueryRowContext(ctx, `SELECT change_event_seq FROM active_activity_threads WHERE thread_id=?1`, id))
	return seq, transaction.Missing(err)
}

// Progress and summary writers must publish to the thread's own session.
func readActivityThread(ctx context.Context, tx *common.Tx, sid, id string) (activitydata.Thread, int64, error) {
	var t activitydata.Thread
	var raw []byte
	var seq int64
	err := tx.QueryRowContext(ctx, `SELECT presentation_json,change_event_seq FROM active_activity_threads WHERE thread_id=?2 AND session_id=?1`, sid, id).Scan(&raw, &seq)
	if err != nil {
		return t, 0, transaction.Missing(err)
	}
	err = json.Unmarshal(raw, &t)
	return t, seq, err
}

func readActivitySections(ctx context.Context, tx *common.Tx, id string, snapshot bool) ([]activitydata.Section, error) {
	out := []activitydata.Section{}
	rows, err := tx.QueryContext(ctx, `SELECT s.presentation_json,w.work_id,`+common.ProgressColumns+`
 FROM activity_sections s JOIN active_work_items w ON w.work_id=CASE WHEN s.work_id=s.thread_id THEN COALESCE((
 SELECT c.work_id FROM active_work_items c WHERE c.parent_work_id=s.thread_id AND c.kind='chat'
 AND (c.metadata_json->>'delegationContinuation'=1 OR COALESCE(c.metadata_json->>'connectorContinuation','')<>'')
 ORDER BY c.created_at DESC LIMIT 1),s.work_id) ELSE s.work_id END
 JOIN work_executions x ON x.work_id=w.work_id WHERE s.thread_id=?1 ORDER BY (s.presentation_json->>'section_order'),s.work_id`, id)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var raw []byte
		var v activitydata.Section
		var id string
		var row common.ProgressRow
		if err = rows.Scan(row.ScanAfter(&raw, &id)...); err != nil {
			return out, err
		}
		if err = json.Unmarshal(raw, &v); err != nil {
			return out, err
		}
		if v.Status == "running" || v.Status == "queued" {
			step := row.Resolve(id, tx.LiveProgress).Current
			// Event writers must compare with the committed step before
			// publishing. A fresh snapshot can also observe lease expiration.
			if v.Current != nil && step.Kind == v.Current.Kind && step.Started.Equal(v.Current.Started) {
				if step.Last.After(v.Current.Last) {
					v.Current.Last = step.Last
				}
			} else if snapshot && step.Kind != "" {
				v.Current = workdata.PublicStep(step, tx.Rules.Activity.Displays[step.Tool])
			}
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func readActivityActions(ctx context.Context, tx *common.Tx, id string, seq int64, q activitydata.Query) (activitydata.Page, error) {
	out := activitydata.Page{Actions: []activitydata.Action{}}
	out.Seq = seq
	if q.Base != nil && *q.Base != seq {
		return out, activitydata.ErrRefresh
	}
	limit, err := activityLimit(q.Limit, 50, 100)
	if err != nil {
		return out, err
	}
	cur := activityCursor{Version: 1, Thread: id}
	if q.Cursor != "" {
		cur, err = decodeActivityCursor(q.Cursor, id, "")
		if err != nil || cur.Before < 1 || cur.Head < cur.Before {
			return out, recorderr.ErrInvalid
		}
	} else {
		if err = tx.QueryRowContext(ctx, `SELECT COALESCE(max(position),0) FROM activity_actions WHERE thread_id=?1`, id).Scan(&cur.Head); err != nil {
			return out, err
		}
		cur.Before = cur.Head + 1
	}
	if err = tx.QueryRowContext(ctx, `SELECT count(*) FROM activity_actions WHERE thread_id=?1 AND position<=?2`, id, cur.Head).Scan(&out.Count); err != nil {
		return out, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT presentation_json,position,action_seq FROM activity_actions WHERE thread_id=?1 AND position<?2 AND position<=?3 ORDER BY position DESC LIMIT ?4`, id, cur.Before, cur.Head, limit+1)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var a activitydata.Action
		var raw []byte
		var index, seq int64
		if err = rows.Scan(&raw, &index, &seq); err != nil {
			return out, err
		}
		if err = json.Unmarshal(raw, &a); err != nil {
			return out, err
		}
		a.Index, a.Seq = index, seq
		out.Actions = append(out.Actions, a)
	}
	if err = rows.Err(); err != nil {
		return out, err
	}
	if len(out.Actions) > limit {
		out.Actions = out.Actions[:limit]
		cur.Before = out.Actions[len(out.Actions)-1].Index
		out.NextCursor = cur.encode()
	}
	for i, j := 0, len(out.Actions)-1; i < j; i, j = i+1, j-1 {
		out.Actions[i], out.Actions[j] = out.Actions[j], out.Actions[i]
	}
	return out, nil
}

func readActivityRecord(ctx context.Context, tx *common.Tx, id string) (activitydata.Record, error) {
	var out activitydata.Record
	var raw []byte
	var t activitydata.Thread
	var seq int64
	err := tx.QueryRowContext(ctx, `SELECT t.presentation_json,t.change_event_seq,t.session_id,p.title,p.kind
 FROM active_activity_threads t JOIN active_session_settings p USING(session_id)
 WHERE t.thread_id=?1`, id).Scan(&raw, &seq, &out.SessionID, &out.SessionTitle, &out.SessionKind)
	if err != nil {
		return out, transaction.Missing(err)
	}
	if err = json.Unmarshal(raw, &t); err != nil {
		return out, err
	}
	sections, err := readActivitySections(ctx, tx, id, true)
	if err != nil {
		return out, err
	}
	page, err := readActivityActions(ctx, tx, id, seq, activitydata.Query{Limit: 10})
	if err != nil {
		return out, err
	}
	t.Follow(sections)
	out.ID, out.Type, out.Timestamp = id, "activity_thread", t.CreatedAt
	out.Title, out.Subtitle, out.StatusTitle, out.Status = t.Name, t.Subtitle, t.StatusTitle, t.Status
	out.Details = activitydata.Details{Thread: t, Sections: sections, Actions: page.Actions, Lazy: true, Count: page.Count, NextCursor: page.NextCursor, Seq: seq}
	return out, nil
}

func (s *ActivityStore) Activity(ctx context.Context, id string) (activitydata.Record, error) {
	var out activitydata.Record
	err := s.activityRead(ctx, func(tx *common.Tx) error {
		var err error
		out, err = readActivityRecord(ctx, tx, id)
		return err
	})
	return out, err
}

const activityPage = `SELECT thread_id FROM active_activity_threads WHERE (created_at,thread_id)<(?1,?2) ORDER BY created_at DESC,thread_id DESC LIMIT ?3`

func (s *ActivityStore) Activities(ctx context.Context, q activitydata.Query) (activitydata.List, error) {
	out := activitydata.List{Activities: []activitydata.Record{}}
	limit, err := activityLimit(q.Limit, 30, 100)
	if err != nil {
		return out, err
	}
	cur := activityCursor{Version: 1, Capabilities: q.Capabilities, Time: "9999-12-31T00:00:00Z", ID: "~"}
	if q.Cursor != "" {
		cur, err = decodeActivityCursor(q.Cursor, "", q.Capabilities)
		if err != nil {
			return out, err
		}
	}
	at, err := time.Parse(time.RFC3339Nano, cur.Time)
	if err != nil {
		return out, recorderr.ErrInvalid
	}
	err = s.activityRead(ctx, func(tx *common.Tx) error {
		var err error
		out.Seq, err = transaction.PanelSeq(ctx, tx)
		if err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, activityPage, common.TimeBind(at), cur.ID, limit+1)
		if err != nil {
			return err
		}
		ids, err := common.CollectRows(rows, common.ScanScalar[string])
		if err != nil {
			return err
		}
		more := len(ids) > limit
		if more {
			ids = ids[:limit]
		}
		for _, id := range ids {
			r, err := readActivityRecord(ctx, tx, id)
			if err != nil {
				return err
			}
			out.Activities = append(out.Activities, r)
		}
		if more {
			last := out.Activities[len(out.Activities)-1]
			cur.ID, cur.Time = last.ID, last.Timestamp
			out.NextCursor = cur.encode()
		}
		return nil
	})
	return out, err
}

func (s *ActivityStore) ActivityActions(ctx context.Context, id string, q activitydata.Query) (activitydata.Page, error) {
	var out activitydata.Page
	err := s.activityRead(ctx, func(tx *common.Tx) error {
		seq, err := activityThreadSeq(ctx, tx, id)
		if err != nil {
			return err
		}
		out, err = readActivityActions(ctx, tx, id, seq, q)
		return err
	})
	return out, err
}

func (s *ActivityStore) ActivityReport(ctx context.Context, id, actionID string, offset int, base *int64) (activitydata.Report, error) {
	var out activitydata.Report
	if offset < 0 {
		return out, recorderr.ErrInvalid
	}
	err := s.activityRead(ctx, func(tx *common.Tx) error {
		seq, err := activityThreadSeq(ctx, tx, id)
		if err != nil {
			return err
		}
		if base != nil && *base != seq {
			return activitydata.ErrRefresh
		}
		out.Seq = seq
		var raw []byte
		var text string
		err = tx.QueryRowContext(ctx, `SELECT presentation_json,report,position,action_seq FROM activity_actions WHERE thread_id=?1 AND action_id=?2`, id, actionID).Scan(&raw, &text, &out.Action.Index, &out.Action.Seq)
		if err != nil {
			return transaction.Missing(err)
		}
		index, aSeq := out.Action.Index, out.Action.Seq
		if err = json.Unmarshal(raw, &out.Action); err != nil {
			return err
		}
		out.Action.Index, out.Action.Seq = index, aSeq
		runes := []rune(text)
		if offset > len(runes) {
			return activitydata.ErrRefresh
		}
		end := offset + 16000
		if end >= len(runes) {
			end = len(runes)
		} else {
			out.Next = &end
		}
		out.Text = string(runes[offset:end])
		return nil
	})
	return out, err
}
