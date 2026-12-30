package assistant

import (
	"context"

	"github.com/dearsprout/sprout/internal/features/chat/titles"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
)

func (r *Runtime) titleSideChat(parent context.Context, work workdata.Work) {
	titles.Generate(parent, work, r.store, r.summaryTimeout, r.savedPromptContext, r.observe)
}
