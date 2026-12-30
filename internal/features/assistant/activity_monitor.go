package assistant

import (
	"context"

	"github.com/dearsprout/sprout/internal/features/activity"
	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
)

func (r *Runtime) monitor() *activity.Monitor {
	return &activity.Monitor{Store: r.store, Observe: r.observe, Prompts: r.currentPromptContext, Timeout: r.summaryTimeout, Model: r.summaryModel,
		Capture: func(ctx context.Context) (context.Context, runagent.Model) {
			var summary runagent.Model
			if r.definitions != nil {
				defs := r.definitions()
				ctx = context.WithValue(ctx, definitionsKey{}, defs)
				summary = defs["activity"].Agent.Model
			}
			return ctx, summary
		}}
}
func (r *Runtime) RunActivityMonitor(ctx context.Context, selectModel func(context.Context, string) (string, error)) {
	r.monitor().RunActivityMonitor(ctx, selectModel)
}
func (r *Runtime) MonitorActivityOnce(ctx context.Context, selectModel func(context.Context, string) (string, error)) error {
	return r.monitor().MonitorActivityOnce(ctx, selectModel)
}
