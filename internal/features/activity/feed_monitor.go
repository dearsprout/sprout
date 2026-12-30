package activity

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	activitydata "github.com/dearsprout/sprout/internal/features/activity/contract"
	promptdata "github.com/dearsprout/sprout/internal/features/prompts/contract"
	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/agent/observation"
	"github.com/dearsprout/sprout/internal/runtime/job"
	"github.com/dearsprout/sprout/internal/shared/quota"
)

type activityFeedStore interface {
	ClaimActivityMonitor(context.Context, time.Duration) (activitydata.Observation, error)
	FinishActivityMonitor(context.Context, activitydata.Observation, *activitydata.Summary) error
}

// MonitorActivityOnce handles one leased approval, header, step batch or finish.
// No tool or transcript is available to the independent observer.
func (r *Monitor) MonitorActivityOnce(ctx context.Context, selectModel func(context.Context, string) (string, error)) error {
	store, ok := r.Store.(activityFeedStore)
	if !ok {
		return nil
	}
	// Pin the definition for both the queue lease and this observation.
	ctx, summary := r.Capture(ctx)
	if !quota.Available(ctx, summary.Ref) {
		return nil
	}
	timeout := summary.Timeout
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	task, err := store.ClaimActivityMonitor(ctx, timeout+5*time.Second)
	if errors.Is(err, job.ErrNoWork) {
		return nil
	}
	if err != nil {
		return err
	}
	model := summary.Ref
	if model == "" && selectModel != nil {
		model, err = selectModel(ctx, "")
	}
	var result *activitydata.Summary
	if err == nil && model != "" {
		ctx = r.Prompts(ctx)
		var input any = task.Input
		var prompt string
		if task.Kind == activitydata.ApprovalSummary {
			task.Approval = ApprovalFacts(task.Approval)
			input = task.Approval
			prompt = promptdata.Resolve(ctx, "approval/explanation")
		} else {
			prompt = promptdata.Resolve(ctx, "activity/rules") + "\n" + promptdata.Resolve(ctx, "activity/"+task.Kind)
		}
		body, marshalErr := json.Marshal(input)
		if marshalErr != nil {
			return marshalErr
		}
		inferCtx, cancel := context.WithTimeout(ctx, timeout)
		reply, inferErr := r.Observe(inferCtx, "activity", observation.Task{Model: model, Prompt: prompt, Input: []runagent.Item{runagent.Text("user", string(body))}})
		cancel()
		if errors.Is(inferErr, quota.ErrPaused) {
			return nil
		}
		err = inferErr
		if err == nil && len(reply.Message.Calls()) != 0 {
			err = errors.New("unexpected activity tool call")
		}
		if err == nil {
			result, err = Decode(task, reply.Message.Text())
		}
	}
	// Mark only this batch as fallback on a provider/format failure.
	if finishErr := store.FinishActivityMonitor(ctx, task, result); finishErr != nil {
		return finishErr
	}
	return err
}
