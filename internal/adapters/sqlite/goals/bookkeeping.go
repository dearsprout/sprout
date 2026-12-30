package goals

import (
	"context"
	"database/sql"
	"errors"
	"reflect"
	"time"

	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	data "github.com/dearsprout/sprout/internal/features/goals/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

const visibleMessages = ` FROM active_session_events se JOIN active_messages m USING(event_seq) JOIN chat_events e USING(event_seq)
 WHERE e.visibility='visible' AND m.role IN ('user','assistant')`
const eligible = ` FROM active_session_settings p JOIN active_sessions s USING(session_id)
 LEFT JOIN goal_review_cursors b USING(session_id)
 WHERE s.archived_at IS NULL AND p.kind IN ('chat','side_chat') AND p.settings_json->'followups'='true'`

// Queue through the normal job admission path, binding the prompt snapshot
// in the same transaction. A pending job owns this session, not the chat lane.
func (s *GoalsStore) TickGoalBookkeeping(ctx context.Context, models []string, now time.Time) error {
	if len(models) == 0 {
		return nil
	}
	return s.Write(ctx, func(tx *common.Tx) error {
		// The writer transaction fences the snapshot, ownership and enqueue.
		rows, err := tx.QueryContext(ctx, `SELECT p.session_id,b.checked_at,COALESCE(b.backoff_seconds,0),
 EXISTS(SELECT 1 FROM active_work_items w WHERE w.session_id=p.session_id
 AND w.kind IN `+common.SessionReviewBlockers+` AND w.status IN ('queued','running')),
 (SELECT max(m.created_at)`+visibleMessages+` AND se.session_id=p.session_id),
 EXISTS(SELECT 1`+visibleMessages+` AND se.session_id=p.session_id AND m.role='user' AND m.event_seq>COALESCE(b.through_event_seq,0)),
 EXISTS(SELECT 1 FROM active_goals g WHERE g.session_id=p.session_id AND g.status IN ('active','paused') AND g.reviewed_at IS NULL),
 (SELECT min(g.follow_up_at) FROM active_goals g WHERE g.session_id=p.session_id AND g.status IN ('active','paused')),
 (SELECT min(g.reviewed_at) FROM active_goals g WHERE g.session_id=p.session_id AND g.status IN ('active','paused'))
 `+eligible+` ORDER BY b.checked_at,p.session_id`)
		if err != nil {
			return err
		}
		defer rows.Close()
		var sessions []string
		for rows.Next() {
			var f data.ScheduleFacts
			if err := rows.Scan(&f.Session, common.TimeInto(&f.Checked), &f.BackoffSeconds, &f.Busy, common.TimeInto(&f.LastMessage), &f.Unread, &f.Unreviewed, common.TimeInto(&f.FollowUp), common.TimeInto(&f.OldestReview)); err != nil {
				return err
			}
			if tx.Rules.Goals.Decide(f, now).Admit {
				sessions = append(sessions, f.Session)
				if len(sessions) == tx.Rules.Goals.Batch {
					break
				}
			}
		}
		if err := rows.Err(); err != nil {
			return err
		}
		if err := rows.Close(); err != nil {
			return err
		}
		for _, sid := range sessions {
			var work workdata.Work
			if err := transaction.Submit(ctx, tx, workdata.Submission{ID: recorderr.NewID(), SessionID: sid, Kind: data.BookkeepingKind, Text: "复核事项", ModelRequest: &workdata.ModelRequest{Candidates: models}}, &work); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO goal_review_cursors(session_id,checked_at) VALUES(?,?)
 ON CONFLICT(session_id) DO UPDATE SET checked_at=excluded.checked_at`, sid, common.TimeBind(now)); err != nil {
				return err
			}
		}
		return nil
	})
}

const ownedSession = eligible + ` AND p.session_id=? AND EXISTS(
 SELECT 1 FROM active_work_items WHERE work_id=? AND session_id=p.session_id AND kind='goal_bookkeeping')`

func readWindow(ctx context.Context, tx *common.Tx, l data.Ledger, through int64) ([]data.Statement, error) {
	rows, err := tx.QueryContext(ctx, `SELECT m.event_seq,m.message_id,m.role,COALESCE(m.body,''),m.created_at`+visibleMessages+`
 AND se.session_id=?1 AND m.event_seq>?2 AND (?3=0 OR m.event_seq<=?3)
 ORDER BY m.event_seq LIMIT ?4`, l.SessionID, l.Cursor, through, data.WindowSize)
	if err != nil {
		return nil, err
	}
	return common.CollectRows(rows, func(row common.Scanner) (data.Statement, error) {
		var m data.Statement
		err := row.Scan(&m.Seq, &m.ID, &m.Role, &m.Text, common.TimeInto(&m.At))
		return m, err
	})
}

func recent(ctx context.Context, tx *common.Tx, sid, id string) ([]data.Entry, error) {
	rows, err := tx.QueryContext(ctx, `SELECT entry_id,kind,title,substr(body,1,512),created_at FROM active_goal_entries
 WHERE session_id=? AND goal_id=? ORDER BY created_at DESC,entry_id DESC LIMIT 8`, sid, id)
	if err != nil {
		return nil, err
	}
	return common.CollectRows(rows, scanGoalEntry)
}

func (s *GoalsStore) LoadBookkeeping(ctx context.Context, w workdata.Work, now time.Time) (data.Ledger, error) {
	l := data.Ledger{SessionID: w.SessionID, ObservedAt: now}
	if w.Kind != data.BookkeepingKind {
		return l, recorderr.ErrInvalid
	}
	tx, err := s.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return l, err
	}
	defer tx.Rollback()
	if _, err := transaction.AssertLease(ctx, tx, w); err != nil {
		return l, err
	}
	err = tx.QueryRowContext(ctx, `SELECT p.research_generation,b.through_event_seq`+ownedSession, w.SessionID, w.ID).Scan(&l.Epoch, &l.Cursor)
	if errors.Is(err, sql.ErrNoRows) {
		return l, recorderr.ErrConflict
	}
	if err != nil {
		return l, err
	}
	l.Messages, err = readWindow(ctx, tx, l, 0)
	if err != nil {
		return l, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT `+transaction.GoalColumns+`, NULL,reviewed_at FROM active_goals
 WHERE session_id=?1 ORDER BY (follow_up_at IS NOT NULL AND follow_up_at<=?2) DESC,
 status IN ('active','paused') DESC,reviewed_at,updated_at DESC,goal_id LIMIT 256`, w.SessionID, common.TimeBind(now))
	if err != nil {
		return l, err
	}
	l.Inventory, err = common.CollectRows(rows, func(row common.Scanner) (data.Record, error) {
		var r data.Record
		err := row.Scan(append(transaction.GoalReadFields(&r.Goal), common.NullableTimeInto(&r.ReviewedAt))...)
		r.Body = proactivitydata.BoundContext(r.Body, 1024)
		return r, err
	})
	if err != nil {
		return l, err
	}
	for i, r := range l.Inventory {
		l.Inventory[i].Recent, err = recent(ctx, tx, w.SessionID, r.ID)
		if err != nil {
			return l, err
		}
	}
	if len(l.Messages) > 0 {
		ids := make([]string, len(l.Messages))
		for i, m := range l.Messages {
			ids[i] = m.ID
		}
		rows, err := tx.QueryContext(ctx, `SELECT c.value->>'messageId',c.value->>'quote' FROM goal_evidence_records e,json_each(e.evidence_json) c
 WHERE e.session_id=? AND c.value->>'messageId' IN (SELECT value FROM json_each(?))`, w.SessionID, common.JsonArray(ids))
		if err != nil {
			return l, err
		}
		l.Claims, err = common.CollectRows(rows, func(row common.Scanner) (data.Citation, error) {
			var c data.Citation
			err := row.Scan(&c.MessageID, &c.Quote)
			return c, err
		})
		if err != nil {
			return l, err
		}
	}
	return l, tx.Commit()
}

// Only the captured prefix is fenced. A later append is input for the next
// job. A deletion or a revoked session invalidates the affected snapshot.
func (s *GoalsStore) CommitBookkeeping(ctx context.Context, w workdata.Work, l data.Ledger, ops []data.Posting) error {
	if w.Kind != data.BookkeepingKind || l.SessionID != w.SessionID {
		return recorderr.ErrInvalid
	}
	return s.Write(ctx, func(tx *common.Tx) error {
		agent, err := transaction.AssertLease(ctx, tx, w)
		if err != nil {
			return err
		}
		var current bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1`+ownedSession+` AND p.research_generation=? AND b.through_event_seq=?)`, l.SessionID, w.ID, l.Epoch, l.Cursor).Scan(&current); err != nil {
			return err
		}
		if !current {
			return recorderr.ErrConflict
		}
		if len(l.Messages) > 0 {
			actual, err := readWindow(ctx, tx, l, l.Through())
			if err != nil {
				return err
			}
			if !reflect.DeepEqual(actual, l.Messages) {
				return recorderr.ErrConflict
			}
		}
		for _, op := range ops {
			if _, err := tx.ExecContext(ctx, "SAVEPOINT posting"); err != nil {
				return err
			}
			err := applyPosting(ctx, tx, w, l, op)
			if err != nil {
				if !errors.Is(err, recorderr.ErrInvalid) && !errors.Is(err, recorderr.ErrConflict) && !errors.Is(err, recorderr.ErrNotFound) {
					return err
				}
				if _, err := tx.ExecContext(ctx, "ROLLBACK TO posting"); err != nil {
					return err
				}
			}
			if _, err := tx.ExecContext(ctx, "RELEASE posting"); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `UPDATE goal_review_cursors SET through_event_seq=?,backoff_seconds=0 WHERE session_id=?`, l.Through(), l.SessionID); err != nil {
			return err
		}
		return transaction.Terminalize(ctx, tx, w.ID, agent, "completed", "", "")
	})
}
