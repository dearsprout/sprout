package contract

import (
	"context"

	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
)

type TranscriptKey struct{}

// WithTranscript supplies the current durable turn to read-only provenance checks.
// The caller owns the slice; handlers only inspect it synchronously.
func WithTranscript(ctx context.Context, messages []runagent.Item) context.Context {
	return context.WithValue(ctx, TranscriptKey{}, messages)
}
