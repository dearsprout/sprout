package goals

import (
	chatstore "github.com/dearsprout/sprout/internal/adapters/sqlite/chat"

	"context"
	"errors"
	goalsdata "github.com/dearsprout/sprout/internal/features/goals/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func (s *GoalsStore) GoalDiscussionContext(ctx context.Context, work workdata.Work) (goalsdata.DiscussionContext, error) {
	refs, err := (&chatstore.ChatStore{DB: s.DB}).WorkMessageCards(ctx, work)
	if err != nil {
		return goalsdata.DiscussionContext{}, err
	}
	key := work.GoalReference
	for _, ref := range refs {
		if ref.Kind != "goal" || ref.SessionID != key.SessionID || ref.ID != key.GoalID {
			continue
		}
		goal, err := s.Goal(ctx, ref.SessionID, ref.ID)
		if errors.Is(err, recorderr.ErrNotFound) {
			return goalsdata.DiscussionContext{Reference: ref, Body: ref.Summary}, nil
		}
		if err != nil {
			return goalsdata.DiscussionContext{}, err
		}
		body := []rune(goal.Body)
		if len(body) > 12_000 {
			body = append(body[:12_000], '…')
		}
		return goalsdata.DiscussionContext{Reference: ref, SourceAvailable: true, Body: string(body),
			Status: goal.Status, Source: goal.Source, Revision: goal.Revision}, nil
	}
	return goalsdata.DiscussionContext{}, recorderr.ErrNotFound
}
