package goals

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	goalsdata "github.com/dearsprout/sprout/internal/features/goals/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

const latestGoalEvents = `SELECT se.session_id, ` + transaction.GoalEventID + ` AS goal_id,e.created_at AS last_event_at` + transaction.OwnerGoalEvents + ` AND (` + transaction.GoalEventID + `) IS NOT NULL`

// SQLite's bare projected created_at follows the row selected by the sole max
// aggregate, so the latest event sequence remains authoritative over clock order.
const latestGoalEventsOrder = ` GROUP BY se.session_id,` + transaction.GoalEventID + ` HAVING max(e.event_seq)`

const goalReadColumns = transaction.GoalColumns + `,last_event_at`

const goalsWithLastEvent = ` FROM active_goals LEFT JOIN latest_goal_events USING(session_id,goal_id)`

const entryColumns = `entry_id,kind,title,body,created_at`

func (s *GoalsStore) Goals(ctx context.Context, sessionID string) ([]goalsdata.Goal, error) {
	return listGoals(ctx, s.Pool, sessionID, goalsdata.UserGoal)
}

func (s *GoalsStore) TrackingGoals(ctx context.Context, sessionID string) ([]goalsdata.Goal, error) {
	return listGoals(ctx, s.Pool, sessionID, goalsdata.AssistantTracking)
}

func (s *GoalsStore) GoalSnapshot(ctx context.Context, sessionID string) (goalsdata.Snapshot, error) {
	var snapshot goalsdata.Snapshot
	tx, err := s.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return snapshot, err
	}
	defer func() { _ = tx.Rollback() }()
	var exists bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM active_sessions WHERE session_id=?1 AND archived_at IS NULL)`, sessionID).Scan(&exists); err != nil {
		return snapshot, err
	}
	if !exists {
		return snapshot, recorderr.ErrNotFound
	}
	items, err := listGoals(ctx, tx, sessionID, "")
	if err != nil {
		return snapshot, err
	}
	snapshot = goalsdata.Snapshot{Goals: []goalsdata.Goal{}, Tracking: []goalsdata.Goal{}}
	for _, item := range items {
		if item.Source == goalsdata.AssistantTracking {
			snapshot.Tracking = append(snapshot.Tracking, item)
		} else {
			snapshot.Goals = append(snapshot.Goals, item)
		}
	}
	return snapshot, tx.Commit()
}

func listGoals(ctx context.Context, db common.Queryer, sessionID string, source goalsdata.Source) ([]goalsdata.Goal, error) {
	rows, err := db.QueryContext(ctx, `WITH latest_goal_events AS (`+latestGoalEvents+` AND se.session_id=?1`+latestGoalEventsOrder+`)
		SELECT `+goalReadColumns+goalsWithLastEvent+`
		WHERE session_id=?1 AND (?2='' OR source=?2) ORDER BY updated_at DESC NULLS LAST,goal_id`, sessionID, source)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []goalsdata.Goal{}
	for rows.Next() {
		goal, err := transaction.ScanGoalWithLastEvent(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, goal)
	}
	return list, rows.Err()
}

func (s *GoalsStore) Goal(ctx context.Context, sessionID, id string) (goalsdata.Goal, error) {
	return transaction.ScanGoalWithLastEvent(s.Pool.QueryRowContext(ctx, transaction.GoalWithLastEventByID, sessionID, id))
}

func (s *GoalsStore) CreateGoal(ctx context.Context, sessionID string, input goalsdata.Creation) (goalsdata.Goal, error) {
	return s.createGoal(ctx, sessionID, input, goalsdata.UserGoal, "")
}

func (s *GoalsStore) CreateTrackingGoal(ctx context.Context, sessionID string, input goalsdata.Creation, key string) (goalsdata.Goal, error) {
	if key != "" && !goalsdata.ValidTrackingKey(key) {
		return goalsdata.Goal{}, fmt.Errorf("%w: tracking key must be a lowercase slug of at most 128 characters", recorderr.ErrInvalid)
	}
	return s.createGoal(ctx, sessionID, input, goalsdata.AssistantTracking, key)
}

func (s *GoalsStore) createGoal(ctx context.Context, sessionID string, input goalsdata.Creation, source goalsdata.Source, trackingKey string) (goalsdata.Goal, error) {
	var goal goalsdata.Goal
	err := s.Write(ctx, func(tx *common.Tx) error {
		var err error
		goal, err = transaction.CreateGoalInTx(ctx, tx, sessionID, input, source, trackingKey)
		return err
	})
	if err != nil {
		return goalsdata.Goal{}, err
	}
	return goal, nil
}

func (s *GoalsStore) UpdateGoal(ctx context.Context, sessionID, id string, change goalsdata.Change) (goalsdata.Goal, error) {
	if err := change.Validate(); err != nil {
		return goalsdata.Goal{}, err
	}
	var goal goalsdata.Goal
	err := s.Write(ctx, func(tx *common.Tx) error {
		before, err := transaction.ScanGoal(tx.QueryRowContext(ctx, transaction.GoalByID+" ", sessionID, id))
		if err != nil {
			return err
		}
		followUp := before.FollowUpAt
		if change.FollowUpAt != nil {
			if before.Source != goalsdata.AssistantTracking || before.Status == goalsdata.Completed || before.Status == goalsdata.Archived {
				return recorderr.ErrInvalid
			}
			followUp = *change.FollowUpAt
		}
		if change.Status != nil && (*change.Status == goalsdata.Archived || *change.Status == goalsdata.Completed) {
			followUp = nil
		}
		goal, err = transaction.ScanGoal(tx.QueryRowContext(ctx, `UPDATE goals SET body=COALESCE(?4,body),
		status=COALESCE(?5,status), title=COALESCE(?6,title), summary=COALESCE(?7,summary),
		category=COALESCE(?8,category),follow_up_at=?9,
        next_due_at=CASE WHEN ?5 IN ('completed','archived') THEN NULL ELSE next_due_at END,
        attention_kind=CASE WHEN ?5 IN ('completed','archived') THEN 'does_not_need_attention' ELSE attention_kind END, revision=revision+1, updated_at=utc_now()
		WHERE session_id=?1 AND goal_id=?2 AND revision=?3 RETURNING `+transaction.GoalColumns,
			sessionID, id, change.Revision, change.Body, change.Status, change.Title, change.Summary, change.Category, common.TimeBind(followUp)))
		if err == nil {
			if err := transaction.RecordGoalTransition(ctx, tx, sessionID, before, goal, "user_update", ""); err != nil {
				return err
			}
			return transaction.AppendGoalUpdateReceipt(ctx, tx, sessionID, &goal, "updated")
		}
		if errors.Is(err, recorderr.ErrNotFound) {
			if _, lookupErr := transaction.ScanGoal(tx.QueryRowContext(ctx, transaction.GoalByID, sessionID, id)); lookupErr != nil {
				return lookupErr
			}
			return recorderr.ErrConflict
		}
		return err
	})
	if err != nil {
		return goalsdata.Goal{}, err
	}
	return goal, nil
}

func (s *GoalsStore) GoalEntries(ctx context.Context, sessionID, id string, before *goalsdata.Cursor) ([]goalsdata.Entry, error) {
	if _, err := s.Goal(ctx, sessionID, id); err != nil {
		return nil, err
	}
	var at *time.Time
	var entryID string
	if before != nil {
		at, entryID = &before.At, before.ID
	}
	rows, err := s.Pool.QueryContext(ctx, `SELECT `+entryColumns+` FROM active_goal_entries
		WHERE session_id=?1 AND goal_id=?2 AND (?3 IS NULL OR (created_at,entry_id)<(?3,?4))
		ORDER BY created_at DESC,entry_id DESC LIMIT ?5`, sessionID, id, common.TimeBind(at), entryID, goalsdata.PageSize+1)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return common.CollectRows(rows, func(row common.Scanner) (goalsdata.Entry, error) {
		var v goalsdata.Entry
		err := row.Scan(&v.ID, &v.Kind, &v.Title, &v.Body, common.TimeInto(&v.At))
		return v, err
	})
}

func (s *GoalsStore) AppendGoalEntry(ctx context.Context, sessionID, goalID, entryID, body string) (goalsdata.Entry, error) {
	if err := goalsdata.ValidateText(body); err != nil {
		return goalsdata.Entry{}, err
	}
	if entryID == "" {
		entryID = recorderr.NewID()
	}
	var entry goalsdata.Entry
	err := s.Write(ctx, func(tx *common.Tx) error {
		var err error
		entry, err = scanGoalEntry(tx.QueryRowContext(ctx, `INSERT INTO goal_entries (session_id,goal_id,entry_id,body)
		SELECT session_id,goal_id,?3,?4 FROM active_goals WHERE session_id=?1 AND goal_id=?2
		ON CONFLICT(session_id,goal_id,entry_id) DO NOTHING
		RETURNING `+entryColumns, sessionID, goalID, entryID, body))
		if err == nil {
			return transaction.AppendGoalUpdate(ctx, tx, sessionID, goalID, "progress_added", entry.ID)
		}
		if !errors.Is(err, recorderr.ErrNotFound) {
			return err
		}
		entry, err = scanGoalEntry(tx.QueryRowContext(ctx, `SELECT `+entryColumns+` FROM active_goal_entries
			WHERE session_id=?1 AND goal_id=?2 AND entry_id=?3`, sessionID, goalID, entryID))
		if err == nil && (entry.Kind != goalsdata.Progress || entry.Body != body) {
			return recorderr.ErrConflict
		}
		return err
	})
	if err != nil {
		return goalsdata.Entry{}, err
	}
	return entry, nil
}

func scanGoalEntry(row common.Scanner) (goalsdata.Entry, error) {
	var entry goalsdata.Entry
	err := row.Scan(&entry.ID, &entry.Kind, &entry.Title, &entry.Body, common.TimeInto(&entry.At))
	return entry, transaction.Missing(err)
}

func (s *GoalsStore) CurrentTracking(ctx context.Context, sid string) ([]goalsdata.CurrentTracking, error) {
	rows, err := s.Pool.QueryContext(ctx, `SELECT goal_id,title,summary,status,revision,COALESCE(tracking_key,''),follow_up_at
 FROM active_goals WHERE session_id=? AND source='assistant_tracking' AND status IN ('active','paused')
 ORDER BY follow_up_at IS NULL,follow_up_at,updated_at DESC,goal_id LIMIT 16`, sid)
	if err != nil {
		return nil, err
	}
	return common.CollectRows(rows, func(row common.Scanner) (goalsdata.CurrentTracking, error) {
		var item goalsdata.CurrentTracking
		err := row.Scan(&item.ID, &item.Title, &item.Summary, &item.Status, &item.Revision, &item.TrackingKey, common.NullableTimeInto(&item.FollowUpAt))
		return item, err
	})
}
