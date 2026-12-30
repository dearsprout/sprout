package transaction

import (
	"context"
	"errors"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	goalsdata "github.com/dearsprout/sprout/internal/features/goals/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	"strings"
)

func goalDiscussionReference(ctx context.Context, tx *common.Tx, key workdata.GoalReference) (chatdata.Card, error) {
	goal, err := ScanGoal(tx.QueryRowContext(ctx, GoalByID, key.SessionID, key.GoalID))
	if errors.Is(err, recorderr.ErrNotFound) {
		return chatdata.Card{}, chatdata.ErrGoalReferenceNotFound
	}
	if err != nil {
		return chatdata.Card{}, err
	}
	title, summary := strings.TrimSpace(goal.Title), goal.Summary
	fallbackTitle, fallbackSummary := (goalsdata.Creation{Body: goal.Body}).DisplayText()
	if title == "" {
		title = fallbackTitle
	}
	if title == "" {
		title = "目标"
	}
	if strings.TrimSpace(summary) == "" {
		summary = fallbackSummary
	}
	return chatdata.Card{Kind: "goal", ID: key.GoalID, SessionID: key.SessionID, Title: title,
		Summary: messageReferenceSummary(summary)}, nil
}
