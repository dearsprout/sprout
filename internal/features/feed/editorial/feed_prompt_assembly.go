package editorial

import (
	"context"
	"slices"
	"strings"

	promptdata "github.com/dearsprout/sprout/internal/features/prompts/contract"
)

func instructions(ctx context.Context, role string, steps ...string) string {
	ids := append([]string{"organization", "standards", role}, steps...)
	parts := make([]string, len(ids))
	for i, id := range ids {
		parts[i] = promptdata.Resolve(ctx, "feed/"+id)
	}
	switch {
	case role == "assignment_desk", role == "pulse_picker", role == "editor" && slices.Contains(steps, "select"):
		parts = append(parts, promptdata.Resolve(ctx, "feed/curation"), promptdata.Resolve(ctx, "feed/cadence"))
	case role == "wire_desk":
		parts = append(parts, promptdata.Resolve(ctx, "feed/curation"))
	}
	return strings.Join(parts, "\n\n")
}
