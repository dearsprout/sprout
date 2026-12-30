package runtimetest

import (
	"context"
)

type ReviewPrompts struct{}

func (ReviewPrompts) Capture(ctx context.Context) (context.Context, error) { return ctx, nil }
func (ReviewPrompts) Resolve(ctx context.Context, id string) string        { return id }
