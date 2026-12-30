package transaction

import (
	"context"
	"fmt"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	goalsdata "github.com/dearsprout/sprout/internal/features/goals/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func goalParentSource(ctx context.Context, tx *common.Tx, sessionID, parentID string) (goalsdata.Source, error) {
	var parentSource goalsdata.Source
	var ancestor *string
	err := tx.QueryRowContext(ctx, `SELECT g.source,g.parent_goal_id
		FROM active_goals g JOIN active_sessions s USING(session_id)
		WHERE g.session_id=?1 AND g.goal_id=?2 AND s.archived_at IS NULL`, sessionID, parentID).Scan(&parentSource, &ancestor)
	if err != nil {
		return "", Missing(err)
	}
	if ancestor != nil {
		return "", fmt.Errorf("%w: a parent goal must be top-level", recorderr.ErrConflict)
	}
	return parentSource, nil
}

func TouchGoalParent(ctx context.Context, tx *common.Tx, sessionID, parentID string) error {
	if parentID == "" {
		return nil
	}
	tag, err := tx.ExecContext(ctx, `UPDATE goals SET revision=revision+1,updated_at=utc_now()
		WHERE session_id=?1 AND goal_id=?2`, sessionID, parentID)
	if err != nil {
		return err
	}
	if common.Affected(tag) != 1 {
		return recorderr.ErrNotFound
	}
	return AppendGoalUpdate(ctx, tx, sessionID, parentID, "updated", "")
}
