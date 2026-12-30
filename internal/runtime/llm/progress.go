package llm

import "context"

// StreamProgress is private host telemetry, independent of the reviewed stream.
// The only identifier allowed here is a name from the request's declarations.
type StreamProgress struct {
	ThinkingChars, OutputChars int
	Arguments                  bool
	Tool                       string
}

type progressKey struct{}

func WithProgress(ctx context.Context, report func(StreamProgress)) context.Context {
	return context.WithValue(ctx, progressKey{}, report)
}
func Progress(ctx context.Context) func(StreamProgress) {
	report, _ := ctx.Value(progressKey{}).(func(StreamProgress))
	return report
}
