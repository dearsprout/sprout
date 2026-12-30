package contract

import "context"

type ordinaryInputKey struct{}

// This scope is set by the host after classification, never decoded from HTTP.
func WithOrdinaryInput(ctx context.Context) context.Context {
	return context.WithValue(ctx, ordinaryInputKey{}, true)
}
func OrdinaryInput(ctx context.Context) bool { v, _ := ctx.Value(ordinaryInputKey{}).(bool); return v }
