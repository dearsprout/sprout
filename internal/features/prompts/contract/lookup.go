package contract

import (
	"context"

	"github.com/dearsprout/sprout/internal/features/prompts/blocks"
)

// Source is the only catalog operation needed by standalone callers.
type Source interface {
	CaptureIfAbsent(context.Context) (context.Context, error)
}

type snapshotKey struct{}
type Lookup func(string) (string, bool)

func WithLookup(ctx context.Context, get Lookup) context.Context {
	return context.WithValue(ctx, snapshotKey{}, get)
}

func Captured(ctx context.Context) bool {
	_, ok := ctx.Value(snapshotKey{}).(Lookup)
	return ok
}

// Resolve reads only the captured generation. Standalone callers without
// a snapshot receive the compiled default.
func Resolve(ctx context.Context, id string) string {
	if get, ok := ctx.Value(snapshotKey{}).(Lookup); ok {
		if v, found := get(id); found {
			return v
		}
		panic("prompt missing from captured snapshot: " + id)
	}
	return Block(id)
}

func WorkRules(ctx context.Context) string { return Resolve(ctx, "shared/work-rules") }

// Block returns a known, complete instruction block without trimming whitespace.
// A missing compiled block is a programming error, not a runtime fallback.
func Block(id string) string {
	data, err := blocks.Files.ReadFile(id + ".md")
	if err != nil {
		panic("missing compiled prompt block: " + id)
	}
	return string(data)
}
