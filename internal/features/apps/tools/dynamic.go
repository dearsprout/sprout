package tools

import (
	"context"
	"time"

	dynamicdata "github.com/dearsprout/sprout/internal/features/apps/dynamic/contract"
	assistantdata "github.com/dearsprout/sprout/internal/features/roles/contract"
	schedulesdata "github.com/dearsprout/sprout/internal/features/schedules/contract"
	tooldata "github.com/dearsprout/sprout/internal/features/tool/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
)

const InspectDynamicApp = "app.inspect"
const ScheduleDynamicAppRefresh = "app.schedule_refresh"
const ScheduleDynamicAppFollowup = "app.schedule_task"

func staticChoice(values ...string) map[string]any {
	return map[string]any{"type": "string", "enum": values}
}
func (r *Tools) RegisterDynamicAppPlanning() {
	definitions, ok := r.Store.(interface {
		CurrentDynamicAppDefinition(context.Context, string) (string, dynamicdata.Definition, error)
	})
	if ok {
		r.Add(InspectDynamicApp, "tools/app-inspect", tooldata.Use(tooldata.Serial, tooldata.Foreground, tooldata.Deferred, tooldata.Standard, tooldata.Show(tooldata.Plain, "检查应用", tooldata.Generic, tooldata.NoActivity)),
			[]rttool.Field{rttool.Required("app_id")}, func(ctx context.Context, _ assistantdata.Invocation, a rttool.Arguments) (any, error) {
				if store, ok := r.Store.(interface {
					AppHead(context.Context, string) (string, string, error)
				}); ok {
					kind, version, err := store.AppHead(ctx, a.Text("app_id"))
					if err != nil {
						return nil, err
					}
					if kind == "static" {
						return map[string]string{"kind": kind, "version": version}, nil
					}
				}
				version, definition, err := definitions.CurrentDynamicAppDefinition(ctx, a.Text("app_id"))
				return struct {
					Kind    string `json:"kind"`
					Version string `json:"version"`
					dynamicdata.Definition
				}{"dynamic", version, definition}, err
			})
	}
	common := []rttool.Field{rttool.Required("app_id"), rttool.Required("version"), rttool.Optional("args_json"),
		rttool.Optional("at"), rttool.Optional("expression"), rttool.Optional("zone")}
	if store, ok := r.Store.(interface {
		CreateDynamicAppScheduleForWork(context.Context, workdata.Work, string, dynamicdata.ScheduleInput) (dynamicdata.Schedule, bool, error)
	}); ok {
		refresh := append(append([]rttool.Field(nil), common...), rttool.Required("action"),
			rttool.Field{Name: "max_runs", Kind: "integer", Schema: map[string]any{"type": "integer", "minimum": 1}})
		r.Add(ScheduleDynamicAppRefresh, "tools/app-schedule-refresh", tooldata.Use(tooldata.Change, tooldata.Foreground, tooldata.Deferred, tooldata.Standard, tooldata.Show(tooldata.Plain, "使用工具 app.schedule_refresh", tooldata.Generic, tooldata.NoActivity)), refresh, func(ctx context.Context, work assistantdata.Invocation, a rttool.Arguments) (any, error) {
			at, expression, zone, err := dynamicTiming(a)
			if err != nil {
				return nil, err
			}
			input := dynamicdata.ScheduleInput{
				ID: work.EffectID(), Version: a.Text("version"), Action: a.Text("action"),
				Args: []byte(a.Text("args_json")), RunAt: at, Cron: expression, TimeZone: zone,
			}
			if a.Has("max_runs") {
				limit := a.Integer("max_runs")
				if limit < 1 || expression == "" {
					return nil, rttool.InputError("max_runs 只接受周期静默刷新的正整数次数")
				}
				input.MaxRuns = &limit
			}
			schedule, _, err := store.CreateDynamicAppScheduleForWork(ctx, work.Work, a.Text("app_id"), input)
			return schedule, err
		})
	}
	if store, ok := r.Store.(interface {
		CreateDynamicAppFollowup(context.Context, workdata.Work, dynamicdata.Followup, schedulesdata.Task) (schedulesdata.Task, error)
	}); ok {
		followup := append(append([]rttool.Field(nil), common...), rttool.Required("query"), rttool.RequiredLiteral("body"),
			rttool.Field{Name: "target", Kind: "string", Required: true,
				Schema: staticChoice(dynamicdata.FollowupCurrent, dynamicdata.FollowupPrimary)},
			rttool.Field{Name: "max_runs", Kind: "integer", Schema: map[string]any{"type": "integer", "minimum": 1}})
		r.Add(ScheduleDynamicAppFollowup, "tools/app-schedule-task", tooldata.Use(tooldata.Change, tooldata.Foreground, tooldata.Deferred, tooldata.Standard, tooldata.Show(tooldata.Plain, "使用工具 app.schedule_task", tooldata.Generic, tooldata.NoActivity)), followup, func(ctx context.Context, work assistantdata.Invocation, a rttool.Arguments) (any, error) {
			at, expression, zone, err := dynamicTiming(a)
			if err != nil {
				return nil, err
			}
			task := schedulesdata.Task{ID: work.EffectID(), Text: a.Text("body"), Cron: expression, TimeZone: zone}
			if a.Has("max_runs") {
				task.MaxRuns = a.Integer("max_runs")
				if task.MaxRuns < 1 || expression == "" {
					return nil, rttool.InputError("max_runs 只接受周期跟进的正整数次数")
				}
			}
			if at != nil {
				task.Due = *at
			}
			return store.CreateDynamicAppFollowup(ctx, work.Work, dynamicdata.Followup{
				AppID: a.Text("app_id"), Version: a.Text("version"), Target: a.Text("target"),
				Call: dynamicdata.Call{Name: a.Text("query"), Args: []byte(a.Text("args_json"))},
			}, task)
		})
	}
}

func dynamicTiming(a rttool.Arguments) (*time.Time, string, string, error) {
	switch {
	case a.Has("at") && !a.Has("expression") && !a.Has("zone"):
		at, err := time.Parse(time.RFC3339, a.Text("at"))
		if err == nil {
			return &at, "", "", nil
		}
	case !a.Has("at") && a.Text("expression") != "" && a.Text("zone") != "":
		return nil, a.Text("expression"), a.Text("zone"), nil
	}
	return nil, "", "", rttool.InputError("请提供一个带时区的日期时间，或五字段周期表达式和 IANA 时区")
}
