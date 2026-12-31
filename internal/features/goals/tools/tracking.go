package tools

import (
	"context"
	"encoding/json"
	"time"

	goalsdata "github.com/dearsprout/sprout/internal/features/goals/contract"
	assistantdata "github.com/dearsprout/sprout/internal/features/roles/contract"
	tooldata "github.com/dearsprout/sprout/internal/features/tool/contract"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
)

func (r *Tools) registerTracking() {
	store, ok := r.Store.(interface {
		CreateTrackingGoal(context.Context, string, goalsdata.Creation, string) (goalsdata.Goal, error)
		TrackingGoals(context.Context, string) ([]goalsdata.Goal, error)
	})
	if !ok {
		return
	}
	r.Add("tracking.create", "tools/tracking-create", tooldata.Use(tooldata.Change, tooldata.Shared, tooldata.Interactive, tooldata.Standard, tooldata.Show(tooldata.Plain, "使用工具 tracking.create", tooldata.Generic, tooldata.NoActivity)),
		[]rttool.Field{rttool.RequiredLiteral("body"), rttool.Optional("key"), rttool.Optional("title"), rttool.Optional("summary"), followUpField()}, func(ctx context.Context, w assistantdata.Invocation, a rttool.Arguments) (any, error) {
			at, err := followUp(a)
			if err != nil {
				return nil, err
			}
			input := goalsdata.Creation{ID: w.EffectID(), Body: a.Text("body"), Metadata: goalMetadata(a)}
			if at != nil {
				input.FollowUpAt = *at
			}
			return store.CreateTrackingGoal(ctx, w.SessionID, input, a.Text("key"))
		})
	r.RegisterGoalActions("tracking", tooldata.Interactive, goalsdata.AssistantTracking, store.TrackingGoals)
}

func followUpField() rttool.Field {
	return rttool.Field{Name: "follow_up_at", Kind: "nullable_string", Schema: map[string]any{"type": []string{"string", "null"}, "format": "date-time"}}
}

func followUp(a rttool.Arguments) (**time.Time, error) {
	if !a.Has("follow_up_at") || string(a["follow_up_at"]) == `""` {
		return nil, nil
	}
	var at *time.Time
	if json.Unmarshal(a["follow_up_at"], &at) != nil {
		return nil, rttool.InputError("follow_up_at must be RFC 3339 or null")
	}
	return &at, nil
}
