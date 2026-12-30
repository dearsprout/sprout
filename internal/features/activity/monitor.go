package activity

import (
	"context"
	"encoding/json"
	"io"
	"strings"
	"time"

	activitydata "github.com/dearsprout/sprout/internal/features/activity/contract"
	promptdata "github.com/dearsprout/sprout/internal/features/prompts/contract"
	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/agent/observation"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/shared/quota"
)

const (
	activityPollInterval = time.Second
	activityCooldown     = 5 * time.Second
	activityTimeout      = 4 * time.Second
	activityAttemptLimit = 4
)

type activityTitleStore interface {
	ActivityTitleTargets(context.Context) ([]activitydata.ActivityTitleTarget, error)
	SetActivityTitle(context.Context, activitydata.ActivityTitleTarget, string) error
}

type Monitor struct {
	Store   any
	Observe func(context.Context, string, observation.Task) (llm.Response, error)
	Capture func(context.Context) (context.Context, runagent.Model)
	Prompts func(context.Context) context.Context
	Timeout func(time.Duration) time.Duration
	Model   func(context.Context, func(context.Context, string) (string, error)) (string, error)
}

func (r *Monitor) Titles(store activityTitleStore, selectModel func(context.Context, string) (string, error)) *TitleMonitor {
	return &TitleMonitor{store: store, runtime: r, selectModel: selectModel, attempts: make(map[string]activityAttempt)}
}

func (m *TitleMonitor) Pending() int { return len(m.attempts) }

type TitleMonitor struct {
	store   activityTitleStore
	runtime *Monitor

	selectModel func(context.Context, string) (string, error)
	attempts    map[string]activityAttempt
}

type activityAttempt struct {
	generation int64
	changedAt  time.Time
	after      time.Time
	count      int
}

// RunActivityMonitor is independent of work execution and never dispatches
// model tool calls or appends conversation messages.
func (r *Monitor) RunActivityMonitor(ctx context.Context, selectModel func(context.Context, string) (string, error)) {
	store, ok := r.Store.(activityTitleStore)
	if !ok {
		return
	}
	monitor := r.Titles(store, selectModel)
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	ticker := time.NewTicker(activityPollInterval)
	defer ticker.Stop()
	done := make(chan struct{}, 1)
	busy := false
	for {
		select {
		case <-ctx.Done():
			if busy {
				<-done
			}
			return
		case <-done:
			busy = false
		case <-ticker.C:
			if projector, ok := r.Store.(interface{ ProjectPendingActivities(context.Context) error }); ok {
				projectCtx, stop := context.WithTimeout(ctx, 2*time.Second)
				_ = projector.ProjectPendingActivities(projectCtx)
				stop()
			}
			if !busy && quota.Available(ctx, "activity") {
				busy = true
				go func() {
					defer func() { done <- struct{}{} }()
					_ = r.MonitorActivityOnce(ctx, selectModel)
					if selectModel != nil && ctx.Err() == nil {
						monitor.Step(r.Prompts(ctx), time.Now())
					}
				}()
			}
		}
	}
}

func (m *TitleMonitor) Step(ctx context.Context, now time.Time) {
	readCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	targets, err := m.store.ActivityTitleTargets(readCtx)
	cancel()
	if err != nil {
		return
	}
	live := make(map[string]int64, len(targets))
	for _, target := range targets {
		live[target.WorkID] = target.Generation
	}
	for workID, attempt := range m.attempts {
		if generation, exists := live[workID]; !exists || generation != attempt.generation {
			delete(m.attempts, workID)
		}
	}
	for _, target := range targets {
		activity := target.Activity.TitleContext()
		previous := m.attempts[target.WorkID]
		if activity == "" || !target.Stable || previous.count >= activityAttemptLimit ||
			previous.changedAt.Equal(target.ChangedAt) || now.Before(previous.after) {
			continue
		}
		m.attempts[target.WorkID] = activityAttempt{generation: target.Generation, changedAt: target.ChangedAt,
			after: now.Add(activityCooldown), count: previous.count + 1}
		m.update(ctx, target, activity)
		return
	}
}

func (m *TitleMonitor) update(ctx context.Context, target activitydata.ActivityTitleTarget, activity string) {
	ctx, cancel := context.WithTimeout(ctx, m.runtime.Timeout(activityTimeout))
	defer cancel()
	model, err := m.runtime.Model(ctx, m.selectModel)
	if err != nil || model == "" {
		return
	}
	text := "当前工作阶段：" + activity
	if activitydata.ValidActivityTitle(target.PreviousTitle) {
		text += "\n上一条状态标题：" + target.PreviousTitle
	}
	reply, err := m.runtime.Observe(ctx, "activity", observation.Task{Model: model, Prompt: TitlePrompt(ctx), Proposals: titleTools(ctx), Input: []runagent.Item{runagent.Text("user", text)}})
	if err != nil || ctx.Err() != nil {
		return
	}
	if title := ParseTitle(runagent.Item{Message: reply.Message}); title != "" && title != target.Activity.Description() && title != activitydata.AssistantWorkingLabel {
		_ = m.store.SetActivityTitle(ctx, target, title)
	}
}

func TitlePrompt(ctx context.Context) string {
	return promptdata.Resolve(ctx, "activity/status-title")
}

func titleTools(ctx context.Context) []llm.Tool {
	return []llm.Tool{
		{Name: "activity_monitor.set_activity_thread_subtitle", Description: promptdata.Resolve(ctx, "tools/activity-monitor-set-activity-thread-subtitle"), Strict: true, Parameters: llm.Schema(map[string]any{
			"type": "object", "additionalProperties": false, "required": []string{"title"},
			"properties": map[string]any{"title": map[string]string{"type": "string"}},
		})},
		{Name: "activity_monitor.do_nothing", Description: promptdata.Resolve(ctx, "tools/activity-monitor-do-nothing"), Strict: true, Parameters: llm.Schema(map[string]any{
			"type": "object", "additionalProperties": false, "properties": map[string]any{}, "required": []string{},
		})},
	}

}

func ParseTitle(reply runagent.Item) string {
	if len(reply.Message.Calls()) != 1 || reply.Message.Calls()[0].Name != "activity_monitor.set_activity_thread_subtitle" || len(reply.Message.Calls()[0].Arguments) > 256 {
		return ""
	}
	decoder := json.NewDecoder(strings.NewReader(reply.Message.Calls()[0].Arguments))
	decoder.DisallowUnknownFields()
	var args struct {
		Title string `json:"title"`
	}
	if err := decoder.Decode(&args); err != nil || decoder.Decode(new(json.RawMessage)) != io.EOF || !activitydata.ValidActivityTitle(args.Title) {
		return ""
	}
	return args.Title
}
