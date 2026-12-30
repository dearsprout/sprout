package editorial

import (
	"context"
	"sync"

	harness "github.com/dearsprout/sprout/internal/runtime/agent/retry"
)

type InferenceTotals struct {
	InferenceCount int            `json:"inferenceCount"`
	TimeoutCount   int            `json:"timeoutCount"`
	ErrorCount     int            `json:"errorCount"`
	FailedStages   map[string]int `json:"failedStages,omitempty"`
}
type feedMetric struct {
	*InferenceTotals

	Stage string `json:"stage"`
	Model string `json:"model"`
	harness.StepObservation
}
type feedMetrics struct {
	mu    sync.Mutex
	items []feedMetric
}
type feedMetricsKey struct{}

func feedStepObserver(ctx context.Context, model, role string) func(harness.StepObservation) {
	collector, _ := ctx.Value(feedMetricsKey{}).(*feedMetrics)
	if collector == nil {
		return nil
	}
	stage := role
	return func(o harness.StepObservation) {
		o.RequestID = ""
		if len(o.ResponseSummary) > 160 {
			o.ResponseSummary = ""
		}
		collector.record(feedMetric{Stage: stage, Model: model, StepObservation: o})
	}
}
func (m *feedMetrics) record(metric feedMetric) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.items = append(m.items, metric)
}

// Rebuild totals from actual attempts, excluding phase clocks and any
// previously checkpointed summary when resuming the desk.
func (m *feedMetrics) snapshot() []feedMetric {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]feedMetric, 0, len(m.items)+1)
	totals := &InferenceTotals{FailedStages: map[string]int{}}
	for _, item := range m.items {
		if item.InferenceTotals != nil {
			continue
		}
		out = append(out, item)

		totals.InferenceCount++
		if item.ErrorKind != "" {
			totals.ErrorCount++
			totals.FailedStages[item.Stage]++
			if item.ErrorKind == "timeout" {
				totals.TimeoutCount++
			}
		}
	}
	return append(out, feedMetric{Stage: "inference_summary", InferenceTotals: totals})
}
