package editorial

import (
	"context"

	"github.com/dearsprout/sprout/internal/features/feed"
	feeddata "github.com/dearsprout/sprout/internal/features/feed/contract"
	promptdata "github.com/dearsprout/sprout/internal/features/prompts/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func FeedTasteEditorPrompt(ctx context.Context) string {
	return promptdata.Resolve(ctx, "feed/taste-editor")
}

type feedTasteModelError struct{ error }

func (e feedTasteModelError) Unwrap() error { return e.error }

type feedTasteStore interface {
	FeedTaste(context.Context, workdata.Work, int64) (feeddata.TasteSnapshot, error)
	SaveFeedTaste(context.Context, workdata.Work, feeddata.TasteInput, []feeddata.TasteNote) (bool, error)
}

func (r *Service) prepareFeedTaste(ctx context.Context, work workdata.Work, plan *feeddata.Plan) error {
	store := r.Store
	if plan.Trigger == feeddata.TriggerManual {
		return nil
	}
	snapshot, err := store.FeedTaste(ctx, work, plan.PromptRevision)
	if err != nil {
		return err
	}
	defer func() { feed.PrepareTaste(plan, snapshot) }()
	if snapshot.Cached || len(snapshot.Input.Observations) == 0 {
		return nil
	}
	var output struct {
		Notes []feeddata.TasteNote `json:"notes"`
	}
	if err := r.generateRoleJSON(ctx, "taste_editor", work.Model, FeedTasteEditorPrompt(ctx), snapshot.Input, &output, func() error {
		if output.Notes == nil || len(snapshot.Input.ValidatedNotes(output.Notes)) != len(output.Notes) {
			return recorderr.ErrInvalid
		}
		return nil
	}); err != nil {
		if feedAgentInfrastructureError(ctx, err) {
			return err
		}
		// The established per-post feedback remains available. A transient
		// taste-editor failure must not replace a prior projection with guesses.
		return feedTasteModelError{err}
	}
	if output.Notes == nil {
		return nil
	}
	output.Notes = snapshot.Input.ValidatedNotes(output.Notes)
	stored, err := store.SaveFeedTaste(ctx, work, snapshot.Input, output.Notes)
	if stored {
		snapshot.Result = output.Notes
	}
	return err
}
