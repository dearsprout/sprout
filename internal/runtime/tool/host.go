package tool

import (
	"context"

	"github.com/dearsprout/sprout/internal/runtime/llm"
)

// Host binds declarations to a caller's work, authorization and history types.
// The runtime owns no policy for these values.
type Host[W, A, I any] interface {
	Annotations(w W, c Call) Annotations
	Handler(name string, w W, auth *A, check func(context.Context, map[string]string) error, uses func([]I) map[string]string) Handler
	Specs(ctx context.Context, work W) []llm.Tool
	HasEffect(call Call) bool
	ApprovalFor(ctx context.Context, work W, round int, call Call) (A, bool, error)
	IndependentRead(work W, call Call) bool
	DeferredSpecs(ctx context.Context, work W, loaded []string) []llm.Tool
}
