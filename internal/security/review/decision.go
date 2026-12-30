package review

import (
	"context"
	"time"
)

type DecisionOption struct {
	Label       string
	Description string // Empty descriptions are sent as null.
}

func Labels(names ...string) []DecisionOption {
	options := make([]DecisionOption, len(names))
	for i, name := range names {
		options[i].Label = name
	}
	return options
}

type DecisionResult struct {
	Answer        string             `json:"answer"`
	Probabilities map[string]float64 `json:"probabilities"`
}

// DecisionModel scores fixed choices, never generated self-reported confidence.
type DecisionModel interface {
	Decide(context.Context, string, string, []DecisionOption) (DecisionResult, error)
}
type ReviewCall struct {
	Stage                          string
	QueueTimeout, InferenceTimeout time.Duration
}
type reviewCallKey struct{}

func WithReviewCall(ctx context.Context, call ReviewCall) context.Context {
	return context.WithValue(ctx, reviewCallKey{}, call)
}
func CurrentReviewCall(ctx context.Context) ReviewCall {
	v, _ := ctx.Value(reviewCallKey{}).(ReviewCall)
	return v
}

// EgressApproval is separate from site permission. It approves one frozen request.
type EgressApproval interface {
	ReviewEgress(context.Context, Scope, OutboundInput, string) error
}
