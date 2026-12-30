package transaction

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	goalsdata "github.com/dearsprout/sprout/internal/features/goals/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

const GoalColumns = `goal_id, body, title, summary, category, status, revision, created_at, updated_at, source, COALESCE(tracking_key,''), COALESCE(parent_goal_id,''),session_id,attention_kind,next_due_at,follow_up_at`

const GoalByID = `SELECT ` + GoalColumns + ` FROM active_goals WHERE session_id=?1 AND goal_id=?2`

const GoalEventID = `e.payload_json ->>'$.data.goalId'`

const lastGoalEventByID = `SELECT e.created_at` + OwnerGoalEvents + ` AND se.session_id=?1
	AND (` + GoalEventID + `)=?2 ORDER BY e.event_seq DESC LIMIT 1`

const GoalWithLastEventByID = `SELECT ` + GoalColumns + `,(` + lastGoalEventByID + `)
	FROM active_goals WHERE session_id=?1 AND goal_id=?2`

func ScanGoal(row common.Scanner) (goalsdata.Goal, error) {
	var goal goalsdata.Goal
	err := row.Scan(goalFields(&goal)...)
	return goal, Missing(err)
}

func goalFields(goal *goalsdata.Goal) []any {
	return []any{&goal.ID, &goal.Body, &goal.Title, &goal.Summary, &goal.Category, &goal.Status,
		&goal.Revision, common.NullableTimeInto(&goal.CreatedAt), common.NullableTimeInto(&goal.UpdatedAt), &goal.Source, &goal.TrackingKey, &goal.ParentGoalID, &goal.SourceSessionID, &goal.AttentionKind, common.NullableTimeInto(&goal.NextDueAt), common.NullableTimeInto(&goal.FollowUpAt)}
}

func GoalReadFields(goal *goalsdata.Goal) []any {
	return append(goalFields(goal), common.NullableTimeInto(&goal.LastEventAt))
}

func ScanGoalWithLastEvent(row common.Scanner) (goalsdata.Goal, error) {
	var goal goalsdata.Goal
	err := row.Scan(GoalReadFields(&goal)...)
	return goal, Missing(err)
}

func CreateGoalInTx(ctx context.Context, tx *common.Tx, sessionID string, input goalsdata.Creation, source goalsdata.Source, trackingKey string) (goalsdata.Goal, error) {
	if err := input.Validate(); err != nil {
		return goalsdata.Goal{}, err
	}
	if source == goalsdata.AssistantTracking && trackingKey != "" {
		// A tracking key stays bound to its goal in this conversation, even after closure.
		var id string
		err := tx.QueryRowContext(ctx, `SELECT goal_id FROM active_goals JOIN active_sessions USING(session_id)
        WHERE session_id=?1 AND archived_at IS NULL AND source='assistant_tracking' AND tracking_key=?2
        ORDER BY active_goals.created_at,goal_id LIMIT 1`, sessionID, trackingKey).Scan(&id)
		if err == nil {
			return ScanGoalWithLastEvent(tx.QueryRowContext(ctx, GoalWithLastEventByID, sessionID, id))
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return goalsdata.Goal{}, err
		}
		input.ID = goalsdata.TrackingID(trackingKey)
	}
	if input.ID == "" {
		input.ID = recorderr.NewID()
	}
	if input.ParentGoalID != "" {
		parentSource, err := goalParentSource(ctx, tx, sessionID, input.ParentGoalID)
		if err != nil {
			return goalsdata.Goal{}, err
		}
		if source != "" && source != parentSource {
			return goalsdata.Goal{}, fmt.Errorf("%w: a parent goal must be of the same source", recorderr.ErrConflict)
		}
		source = parentSource
	}
	title, summary := input.DisplayText()
	var category workdata.GoalCategory
	if input.Category != nil {
		category = *input.Category
	}
	goal, err := ScanGoal(tx.QueryRowContext(ctx, `INSERT INTO goals(session_id,goal_id,body,title,summary,category,status,source,tracking_key,parent_goal_id,follow_up_at)
 SELECT session_id,?2,?3,?4,?5,?6,'active',?7,NULLIF(?8,''),NULLIF(?9,''),?10 FROM active_sessions WHERE session_id=?1 AND archived_at IS NULL ON CONFLICT(session_id,goal_id) DO NOTHING RETURNING `+GoalColumns,
		sessionID, input.ID, input.Body, title, summary, category, source, trackingKey, input.ParentGoalID, common.TimeBind(input.FollowUpAt)))
	if err == nil {
		if _, err := tx.ExecContext(ctx, `INSERT INTO goal_entries(session_id,goal_id,entry_id,kind,title,body,created_at) SELECT session_id,goal_id,?3,'created',title,summary,created_at FROM active_goals WHERE session_id=?1 AND goal_id=?2`, sessionID, input.ID, recorderr.NewID()); err != nil {
			return goalsdata.Goal{}, err
		}
		if err := AppendGoalUpdateReceipt(ctx, tx, sessionID, &goal, "created"); err != nil {
			return goalsdata.Goal{}, err
		}
		return goal, TouchGoalParent(ctx, tx, sessionID, input.ParentGoalID)
	}
	if !errors.Is(err, recorderr.ErrNotFound) {
		return goalsdata.Goal{}, err
	}
	goal, err = ScanGoalWithLastEvent(tx.QueryRowContext(ctx, GoalWithLastEventByID+`
		AND EXISTS (SELECT 1 FROM active_sessions WHERE session_id=?1 AND archived_at IS NULL)`, sessionID, input.ID))
	if err != nil {
		return goalsdata.Goal{}, err
	}
	if goal.ParentGoalID != input.ParentGoalID || goal.Source != source || goal.TrackingKey != trackingKey ||
		((source == goalsdata.UserGoal || input.ParentGoalID != "") && !input.Matches(goal)) {
		return goalsdata.Goal{}, recorderr.ErrConflict
	}
	return goal, nil
}

type GoalUpdate struct {
	GoalID  string `json:"goalId"`
	Change  string `json:"change"`
	EntryID string `json:"entryId,omitempty"`
}

func AppendGoalUpdate(ctx context.Context, tx *common.Tx, sessionID, goalID, change, entryID string) error {
	data, err := json.Marshal(GoalUpdate{GoalID: goalID, Change: change, EntryID: entryID})
	if err != nil {
		return err
	}
	return AppendEvent(ctx, tx, sessionID, "", "goal.updated", "", "", data)
}

func AppendGoalUpdateReceipt(ctx context.Context, tx *common.Tx, sessionID string, goal *goalsdata.Goal, change string) error {
	if err := AppendGoalUpdate(ctx, tx, sessionID, goal.ID, change, ""); err != nil {
		return err
	}
	return tx.QueryRowContext(ctx, `SELECT (`+lastGoalEventByID+`)`, sessionID, goal.ID).Scan(common.NullableTimeInto(&goal.LastEventAt))
}
