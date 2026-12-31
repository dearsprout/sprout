package tools

import (
	"context"
	"encoding/json"
	"strings"

	appsdata "github.com/dearsprout/sprout/internal/features/apps/contract"
	"github.com/dearsprout/sprout/internal/features/delegation"
	assistantdata "github.com/dearsprout/sprout/internal/features/roles/contract"
	tooldata "github.com/dearsprout/sprout/internal/features/tool/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
	"github.com/dearsprout/sprout/internal/shared/toolresult"
)

type Tools struct {
	*assistantdata.Registration
	Store   any
	Preview func(context.Context, assistantdata.Invocation, rttool.Arguments) (any, error)
}

const List = "app.list"
const Build = "app.build"

type builds interface {
	ActiveAppTitles(context.Context) ([]appsdata.AppTitle, error)
	SubmitAppBuild(context.Context, workdata.Work, string, appsdata.Brief, func(workdata.Work, workdata.Submission, *workdata.Work) (workdata.Submission, error)) (appsdata.BuildReceipt, error)
	AppBuildReceipt(context.Context, workdata.Work, string) (appsdata.BuildReceipt, bool, error)
}

func (r *Tools) RegisterApps() {
	store, ok := r.Store.(builds)
	if !ok {
		return
	}
	r.Add(List, "tools/app-list", tooldata.Use(tooldata.Parallel, tooldata.Foreground, tooldata.Deferred, tooldata.Standard, tooldata.Show(tooldata.Plain, "查看应用列表", tooldata.Generic, tooldata.NoActivity)), nil, func(ctx context.Context, w assistantdata.Invocation, _ rttool.Arguments) (any, error) {
		apps, err := store.ActiveAppTitles(ctx)
		return map[string]any{"apps": apps, "titles_untrusted": true}, err
	})
	entry := r.Entries.Get(List)
	entry.Allowed = func(w workdata.Work) bool { return w.InteractiveChat() }
	r.Entries.Set(List, entry)
	if r.Preview != nil {
		const preview = "app.preview"
		r.Add(preview, "tools/app-preview", tooldata.Use(tooldata.Change, tooldata.Foreground, tooldata.Deferred, tooldata.Standard, tooldata.Show(tooldata.Plain, "发送草稿截图", tooldata.Generic, tooldata.NoActivity)), []rttool.Field{rttool.Required("build_id"), {Name: "frame", Kind: "integer", Schema: map[string]any{"type": "integer", "minimum": 1}}}, r.Preview)
		e := r.Entries.Get(preview)
		e.Allowed = func(w workdata.Work) bool { return w.InteractiveChat() }
		r.Entries.Set(preview, e)
	}
	r.Add(Build, "tools/app-build", tooldata.Use(tooldata.Change, tooldata.Foreground, tooldata.Deferred, tooldata.Standard, tooldata.Show(tooldata.Dispatch, "安排应用搭建", tooldata.Generic, tooldata.NoActivity)), []rttool.Field{rttool.Required("title"), rttool.Required("request"),
		{Name: "kind", Kind: "string", Schema: staticChoice("static", "dynamic")}, rttool.Optional("app_id"), {Name: "upgrade_to_dynamic", Kind: "boolean"}, rttool.Optional("materials"), rttool.Optional("refresh"), {Name: "force_new", Kind: "boolean"}},
		func(ctx context.Context, w assistantdata.Invocation, a rttool.Arguments) (any, error) {
			b := appsdata.Brief{UpgradeToDynamic: a.Boolean("upgrade_to_dynamic"), ForceNew: a.Boolean("force_new"), Title: strings.TrimSpace(a.Text("title")), Request: a.Text("request"), Kind: a.Text("kind"), AppID: a.Text("app_id"), Materials: a.Text("materials"), Refresh: a.Text("refresh")}
			if !w.InteractiveChat() || !appsdata.ValidText(b.Title, 100) || (b.AppID == "" && b.Kind != "static" && b.Kind != "dynamic") || (b.AppID != "" && !appsdata.ValidID(b.AppID)) {
				return nil, rttool.InputError("请核对标题和应用标识，新建应用须指定 kind 为 static 或 dynamic")
			}
			if b.UpgradeToDynamic && (b.AppID == "" || b.Kind == "static" || b.ForceNew) {
				return nil, rttool.InputError("原地升级请提供已有静态应用的 app_id，省略 kind 和 force_new")
			}
			receipt, err := store.SubmitAppBuild(ctx, w.Work, w.EffectID(), b, delegation.Policy{}.Prepare)
			if err == nil && !receipt.Accepted {
				raw, _ := json.Marshal(receipt)
				return assistantdata.ImageResult{Text: string(raw), Outcome: toolresult.ToolFailed}, nil
			}
			return receipt, err
		})
}

func (r *Tools) RecoverInterruptedEffect(ctx context.Context, w workdata.Work, c rttool.Call) (string, bool, error) {
	store, ok := r.Store.(builds)
	if !ok || c.Name != Build || !w.InteractiveChat() {
		return "", false, nil
	}
	receipt, found, err := store.AppBuildReceipt(ctx, w, (assistantdata.Invocation{Work: w, Call: c}).EffectID())
	if err != nil || !found {
		return "", false, err
	}
	raw, err := json.Marshal(receipt)
	return string(raw), err == nil, err
}
