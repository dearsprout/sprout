package editorial

import (
	"context"
	promptdata "github.com/dearsprout/sprout/internal/features/prompts/contract"
	"strings"
)

func instructions(ctx context.Context, role string, steps ...string) string {
	ids := append([]string{"organization", "standards", role}, steps...)
	parts := make([]string, len(ids))
	for i, id := range ids {
		parts[i] = promptdata.Resolve(ctx, "feed/"+id)
	}
	return strings.Join(parts, "\n\n")
}
