package tools

import (
	"context"
	"encoding/json"
	"time"

	a "github.com/dearsprout/sprout/internal/features/roles/contract"
	tooldata "github.com/dearsprout/sprout/internal/features/tool/contract"
	w "github.com/dearsprout/sprout/internal/features/work/contract"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
	p "github.com/dearsprout/sprout/internal/security/review/permission"
)

type Instance interface {
	UpdateCheck(context.Context) (any, error)
	UpdateApply(context.Context, a.Invocation) (any, error)
	RecoverUpdate(context.Context, a.Invocation) (string, bool, error)
	Settings(context.Context, string) (Settings, error)
	PreviewSetting(context.Context, int64, string, json.RawMessage) (string, string, error)
	SetSetting(context.Context, int64, string, json.RawMessage) (SettingResult, error)
	Restart(context.Context, a.Invocation) error
	RecoverRestart(context.Context, a.Invocation) (string, bool, error)
}
type Settings struct {
	Revision int64              `json:"revision"`
	Sections map[string]Section `json:"sections,omitempty"`
	Items    map[string]Setting `json:"items,omitempty"`
}
type Section struct {
	Count    int      `json:"count"`
	Editable []string `json:"editable,omitempty"`
}
type Setting struct {
	Label        string `json:"label,omitempty"`
	Value        any    `json:"value,omitempty"`
	Configured   *bool  `json:"configured,omitempty"`
	Source       string `json:"source"`
	Editable     bool   `json:"editable"`
	NeedsRestart bool   `json:"needs_restart"`
	Allowed      string `json:"allowed,omitempty"`
	Reason       string `json:"reason,omitempty"`
}
type SettingResult struct {
	Revision     int64  `json:"revision"`
	Field        string `json:"field"`
	Value        any    `json:"value,omitempty"`
	NeedsRestart bool   `json:"needs_restart"`
}

func RegisterInstance(r *a.Registration, instance Instance) {
	get := a.MakeEntry("sprout.get_config", "tools/sprout-get-config", policy(tooldata.Serial, "查看普通设置"), []rttool.Field{rttool.Optional("section")}, func(ctx context.Context, _ a.Invocation, args rttool.Arguments) (any, error) {
		return instance.Settings(ctx, args.Text("section"))
	})
	get.Allowed = w.Work.ForegroundText
	r.Entries.Set(get.Spec.Name, get)
	set := a.MakeEntry("sprout.set_config", "tools/sprout-set-config", policy(tooldata.Change, "修改普通设置"), []rttool.Field{
		{Name: "revision", Kind: "integer", Required: true}, rttool.Required("field"),
		{Name: "value", Kind: "json", Required: true, Schema: map[string]any{"description": "按字段要求传值，null 恢复默认", "anyOf": []any{
			map[string]string{"type": "string"}, map[string]string{"type": "number"}, map[string]string{"type": "boolean"},
			map[string]any{"type": "array", "items": map[string]string{"type": "string"}}, map[string]string{"type": "object"}, map[string]string{"type": "null"},
		}}},
	}, func(ctx context.Context, _ a.Invocation, args rttool.Arguments) (any, error) {
		return instance.SetSetting(ctx, args.Integer("revision"), args.Text("field"), args["value"])
	})
	set.Allowed = w.Work.ForegroundText
	set.Approval = func(ctx context.Context, work w.Work, c rttool.Call, args rttool.Arguments) (p.Action, error) {
		title, detail, err := instance.PreviewSetting(ctx, args.Integer("revision"), args.Text("field"), args["value"])
		if err != nil {
			return p.Action{}, err
		}
		return a.InstanceCard(work, c, title, detail, nil), nil
	}
	r.RegisterScreenOnly(set)
	restart := a.MakeEntry("sprout.restart", "tools/sprout-restart", tooldata.Use(tooldata.Change, tooldata.Foreground, tooldata.Deferred, 120*time.Second, tooldata.Show(tooldata.Plain, "重启服务", "正在等待重启", tooldata.NoActivity)), nil, func(ctx context.Context, i a.Invocation, _ rttool.Arguments) (any, error) {
		return nil, instance.Restart(ctx, i)
	})
	restart.Allowed = w.Work.MainText
	restart.Approval = func(_ context.Context, work w.Work, c rttool.Call, _ rttool.Arguments) (p.Action, error) {
		return a.InstanceCard(work, c, "重启服务", "等待其他任务、通话结束和浏览器窗口关闭，最多等 60 秒。重启后在本轮继续。", nil), nil
	}
	r.RegisterScreenOnly(restart)
	check := a.MakeEntry("sprout.check_update", "tools/sprout-check-update", policy(tooldata.Serial, "检查更新"), nil, func(ctx context.Context, _ a.Invocation, _ rttool.Arguments) (any, error) {
		return instance.UpdateCheck(ctx)
	})
	check.Allowed = w.Work.MainText
	r.Entries.Set(check.Spec.Name, check)
	apply := a.MakeEntry("sprout.apply_update", "tools/sprout-apply-update", tooldata.Use(tooldata.Change, tooldata.Foreground, tooldata.Deferred, 12*time.Minute, tooldata.Show(tooldata.Plain, "升级服务", "正在等待升级", tooldata.NoActivity)), nil, func(ctx context.Context, i a.Invocation, _ rttool.Arguments) (any, error) {
		return instance.UpdateApply(ctx, i)
	})
	apply.Allowed = w.Work.MainText
	apply.Approval = func(_ context.Context, work w.Work, c rttool.Call, _ rttool.Arguments) (p.Action, error) {
		return a.InstanceCard(work, c, "升级服务", "安装最新版本。等待任务、通话结束和浏览器窗口关闭后重启，在本轮继续。", nil), nil
	}
	r.RegisterScreenOnly(apply)
}
