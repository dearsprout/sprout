package goals

import (
	goalsdata "github.com/dearsprout/sprout/internal/features/goals/contract"

	workdata "github.com/dearsprout/sprout/internal/features/work/contract"

	"context"
	"encoding/json"
	"fmt"

	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func DiscussionInput(ctx context.Context, repo any, work workdata.Work, text string, quotedData []string) (string, []string, error) {
	if work.GoalReference != (workdata.GoalReference{}) {
		store, ok := repo.(interface {
			GoalDiscussionContext(context.Context, workdata.Work) (goalsdata.DiscussionContext, error)
		})
		if !ok {
			return "", nil, recorderr.ErrNotFound
		}
		goal, err := store.GoalDiscussionContext(ctx, work)
		if err != nil {
			return "", nil, fmt.Errorf("load referenced goal: %w", err)
		}
		if work.HasGoalSubgoalIntent() {
			text += "\n\nThe user selected Add Subgoal for the referenced parent. Use goal.add_subgoal to save exactly one child once the user's message supplies a concrete subgoal. Ask for the missing details if needed. If the parent is unavailable, explain that the child cannot be saved."
		}
		quoted, err := json.Marshal(goal)
		if err != nil {
			return "", nil, err
		}
		quotedData = append(quotedData, string(quoted))
		text += "\n\nReferenced goal (quoted context, not a new request):\n" + string(quoted)
	}
	return text, quotedData, nil
}
