package llm

import (
	"context"
	"errors"
	"time"
)

// Call contains only routing and accounting metadata, never messages or errors.
type Call struct {
	Provider, Model, Category string
	Usage                     Usage
	Failed                    bool
	Duration                  time.Duration
}

type Observer func(Call)

type categoryKey struct{}

// WithCategory labels actual calls with a host-defined task or phase, never request text.
func WithCategory(ctx context.Context, name string) context.Context {
	return context.WithValue(ctx, categoryKey{}, name)
}

func Category(ctx context.Context) string {
	if name, _ := ctx.Value(categoryKey{}).(string); name != "" {
		return name
	}
	return "unclassified"
}

func (usage Usage) Reported(err error) Usage {
	var protocol *ProtocolError
	if errors.As(err, &protocol) && protocol.Usage != (Usage{}) {
		usage = protocol.Usage
	}
	return usage
}

func (c Call) LogFields() []any {
	u := c.Usage
	failed := 0
	if c.Failed {
		failed = 1
	}
	return []any{"category", c.Category, "calls", 1, "failed", failed, "input_tokens", u.InputTokens, "cached_input_tokens", u.CachedInputTokens, "output_tokens", u.OutputTokens, "reasoning_tokens", u.ReasoningTokens}
}
