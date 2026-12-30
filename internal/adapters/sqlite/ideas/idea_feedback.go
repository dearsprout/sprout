package ideas

import (
	"context"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	ideasdata "github.com/dearsprout/sprout/internal/features/ideas/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

const suppressedIdeas = `SELECT idea_id FROM idea_preferences WHERE decision='dismissed' OR feedback='feedback_down'`

func (s *IdeasStore) DecideIdea(ctx context.Context, id string, input ideasdata.DecisionInput) error {
	if input.Decision != "dismissed" {
		return recorderr.ErrInvalid
	}
	return s.mutateIdeaPreference(ctx, id, &input, nil)
}

func (s *IdeasStore) FeedbackIdea(ctx context.Context, id string, input ideasdata.FeedbackInput) error {
	input, err := input.Normalize()
	if err != nil {
		return err
	}
	return s.mutateIdeaPreference(ctx, id, nil, &input)
}

func (s *IdeasStore) mutateIdeaPreference(ctx context.Context, id string, decision *ideasdata.DecisionInput, feedback *ideasdata.FeedbackInput) error {
	return s.Write(ctx, func(tx *common.Tx) error {
		var owner any
		if _, err := s.Rules.Ideas.Get(id); err != nil {
			var session string
			if err := tx.QueryRowContext(ctx, `SELECT i.owner_session_id FROM active_ideas i
    JOIN active_session_settings p ON p.session_id=i.owner_session_id
    JOIN active_sessions s ON s.session_id=i.owner_session_id
    WHERE i.idea_id=?1 AND p.is_primary AND s.archived_at IS NULL`, id).Scan(&session); err != nil {
				return transaction.Missing(err)
			}
			owner = session
		}
		if decision != nil {
			_, err := tx.ExecContext(ctx, `INSERT INTO idea_preferences(idea_id,owner_session_id,decision) VALUES(?1,?2,?3)
    ON CONFLICT(idea_id) DO UPDATE SET decision=excluded.decision,updated_at=utc_now()
    WHERE idea_preferences.decision<>excluded.decision`, id, owner, decision.Decision)
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO idea_preferences(idea_id,owner_session_id,feedback,reason) VALUES(?1,?2,?3,?4)
   ON CONFLICT(idea_id) DO UPDATE SET feedback=excluded.feedback,reason=excluded.reason,updated_at=utc_now()
   WHERE idea_preferences.feedback<>excluded.feedback OR idea_preferences.reason<>excluded.reason`, id, owner, feedback.Kind, feedback.Reason)
		return err
	})
}
