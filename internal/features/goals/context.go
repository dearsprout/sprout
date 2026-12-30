package goals

import (
	"context"
	"encoding/json"

	data "github.com/dearsprout/sprout/internal/features/goals/contract"
	promptdata "github.com/dearsprout/sprout/internal/features/prompts/contract"
	"github.com/dearsprout/sprout/internal/runtime/prompt"
)

type TrackingReader interface {
	CurrentTracking(context.Context, string) ([]data.CurrentTracking, error)
}

func TrackingGuidance(ctx context.Context) string { return promptdata.Resolve(ctx, "goals/current") }

func TrackingContext(store TrackingReader, sid string) prompt.Dynamic {
	return func(ctx context.Context, _ prompt.RenderInput) (string, error) {
		items, err := store.CurrentTracking(ctx, sid)
		if err != nil {
			return "", err
		}
		if len(items) == 0 {
			return "", nil
		}
		raw, err := json.Marshal(map[string]any{"currentTracking": items})
		if err != nil {
			return "", err
		}
		return string(raw), nil
	}
}
