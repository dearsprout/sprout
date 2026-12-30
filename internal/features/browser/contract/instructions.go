package contract

import (
	"context"

	promptdata "github.com/dearsprout/sprout/internal/features/prompts/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
)

// BrowserModeInstructions is selected from persisted host metadata, never from
// the assignment text or page content. Report-only inference uses it too.
func BrowserModeInstructions(ctx context.Context, work workdata.Work) string {
	if work.BackgroundSilent {
		return promptdata.Resolve(ctx, "browser/background-task")
	}
	return promptdata.Resolve(ctx, "browser/foreground-task")
}
