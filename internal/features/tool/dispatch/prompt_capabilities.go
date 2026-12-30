package dispatch

import (
	"context"

	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/prompt"
)

func (r *Dispatcher) FilterPrompt(ctx context.Context, work workdata.Work, text string) (string, error) {
	available := map[string]bool{}
	for _, spec := range r.Specs(ctx, work) {
		available[spec.Name] = true
	}
	return prompt.FilterTools(text, available)
}
