package goals

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	goalsdata "github.com/dearsprout/sprout/internal/features/goals/contract"
)

func (s *GoalsStore) OwnerGoalSnapshot(ctx context.Context) (goalsdata.OwnerSnapshot, error) {
	snapshot := goalsdata.OwnerSnapshot{Goals: []goalsdata.OwnedGoal{}, Tracking: []goalsdata.OwnedGoal{}}
	tx, err := s.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return snapshot, err
	}
	defer func() { _ = tx.Rollback() }()

	rows, err := tx.QueryContext(ctx, `WITH latest_goal_events AS (`+latestGoalEvents+latestGoalEventsOrder+`)
		SELECT `+goalReadColumns+`,session_id`+goalsWithLastEvent+`
		ORDER BY updated_at DESC NULLS LAST,session_id,goal_id`)
	if err != nil {
		return snapshot, err
	}
	for rows.Next() {
		var item goalsdata.OwnedGoal
		if err := rows.Scan(append(transaction.GoalReadFields(&item.Goal), &item.SessionID)...); err != nil {
			rows.Close()
			return snapshot, err
		}
		if item.Source == goalsdata.AssistantTracking {
			snapshot.Tracking = append(snapshot.Tracking, item)
		} else {
			snapshot.Goals = append(snapshot.Goals, item)
		}
	}
	if err := rows.Err(); err != nil {
		return snapshot, err
	}
	err = tx.QueryRowContext(ctx, `SELECT COALESCE((SELECT e.event_seq`+transaction.OwnerGoalEvents+
		` ORDER BY e.event_seq DESC LIMIT 1),0)`).Scan(&snapshot.Revision)
	if err != nil {
		return snapshot, err
	}
	return snapshot, tx.Commit()
}

func (s *GoalsStore) OwnerGoalEvents(ctx context.Context, after int64) ([]goalsdata.OwnerEvent, error) {
	rows, err := s.Pool.QueryContext(ctx, `SELECT e.event_seq,se.session_id,e.created_at,e.payload_json`+transaction.OwnerGoalEvents+
		` AND e.event_seq>?1 ORDER BY e.event_seq LIMIT 128`, after)
	if err != nil {
		return nil, err
	}
	return common.CollectRows(rows, func(row common.Scanner) (goalsdata.OwnerEvent, error) {
		var event goalsdata.OwnerEvent
		var raw []byte
		if err := row.Scan(&event.Seq, &event.SessionID, common.TimeInto(&event.At), &raw); err != nil {
			return event, err
		}
		var payload transaction.EventPayload
		if err := json.Unmarshal(raw, &payload); err != nil {
			return event, fmt.Errorf("decode goal event %d: %w", event.Seq, err)
		}
		var update transaction.GoalUpdate
		if err := json.Unmarshal(payload.Data, &update); err != nil {
			return event, fmt.Errorf("decode goal event %d data: %w", event.Seq, err)
		}
		event.GoalID, event.Change, event.EntryID = update.GoalID, update.Change, update.EntryID
		return event, nil
	})
}
