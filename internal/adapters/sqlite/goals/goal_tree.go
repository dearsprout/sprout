package goals

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	goalsdata "github.com/dearsprout/sprout/internal/features/goals/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	"slices"
)

func (s *GoalsStore) AddGoalSubgoal(ctx context.Context, work workdata.Work, input goalsdata.Creation) (goalsdata.Goal, error) {
	if input.ID != "" || input.ParentGoalID != "" {
		return goalsdata.Goal{}, fmt.Errorf("%w: the accepted goal action identifies the child and parent", recorderr.ErrInvalid)
	}
	var child goalsdata.Goal
	err := s.Write(ctx, func(tx *common.Tx) error {
		if _, err := transaction.AssertLease(ctx, tx, work); err != nil {
			return err
		}
		var raw []byte
		if err := tx.QueryRowContext(ctx, `SELECT metadata_json FROM active_work_items WHERE work_id=?1`, work.ID).Scan(&raw); err != nil {
			return err
		}
		var accepted workdata.Submission
		if err := json.Unmarshal(raw, &accepted); err != nil {
			return err
		}
		if !accepted.HasGoalSubgoalIntent() {
			return recorderr.ErrInvalid
		}
		key := accepted.GoalReference
		hash := sha256.Sum256([]byte("goal-subgoal:" + work.ID))
		input.ID = fmt.Sprintf("subgoal-%x", hash[:16])
		input.ParentGoalID = key.GoalID
		var err error
		child, err = transaction.CreateGoalInTx(ctx, tx, key.SessionID, input, "", "")
		return err
	})
	if err != nil {
		return goalsdata.Goal{}, err
	}
	return child, nil
}

func (s *GoalsStore) DeleteGoal(ctx context.Context, sessionID, goalID string, revision int64) error {
	if revision <= 0 {
		return fmt.Errorf("%w: a positive goal revision is required", recorderr.ErrInvalid)
	}
	return s.Write(ctx, func(tx *common.Tx) error {
		var current int64
		var parentID string
		err := tx.QueryRowContext(ctx, `SELECT revision,COALESCE(parent_goal_id,'')
			FROM active_goals WHERE session_id=?1 AND goal_id=?2 `, sessionID, goalID).Scan(&current, &parentID)
		if errors.Is(err, sql.ErrNoRows) {
			err = tx.QueryRowContext(ctx, `SELECT revision FROM goals WHERE deleted_at IS NOT NULL AND EXISTS (SELECT 1 FROM active_sessions WHERE session_id=?1) AND session_id=?1 AND goal_id=?2`, sessionID, goalID).Scan(&current)
			if err != nil {
				return transaction.Missing(err)
			}
			if current != revision {
				return recorderr.ErrConflict
			}
			return nil
		}
		if err != nil {
			return err
		}
		if current != revision {
			return recorderr.ErrConflict
		}
		ids, err := recordGoalDeletion(ctx, tx, sessionID, goalID)
		if err != nil {
			return err
		}
		for _, id := range ids {
			if err := transaction.AppendGoalUpdate(ctx, tx, sessionID, id, "deleted", ""); err != nil {
				return err
			}
		}
		return transaction.TouchGoalParent(ctx, tx, sessionID, parentID)
	})
}

func recordGoalDeletion(ctx context.Context, tx *common.Tx, sessionID, goalID string) ([]string, error) {
	rows, err := tx.QueryContext(ctx, `WITH RECURSIVE branch(goal_id) AS (
		SELECT goal_id FROM active_goals WHERE session_id=?1 AND goal_id=?2
		UNION
		SELECT child.goal_id FROM active_goals child JOIN branch parent ON child.parent_goal_id=parent.goal_id
		WHERE child.session_id=?1
	)
 UPDATE goals SET deleted_at=utc_now() WHERE session_id=?1 AND goal_id IN (SELECT goal_id FROM branch)
 RETURNING goal_id`, sessionID, goalID)
	if err != nil {
		return nil, err
	}
	ids, err := common.CollectRows(rows, common.ScanScalar[string])
	slices.Sort(ids)
	return ids, err
}
