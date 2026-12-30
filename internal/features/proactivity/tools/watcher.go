package tools

import (
	"context"
	"crypto/sha256"
	"fmt"
	"strings"
	"time"

	data "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	"github.com/dearsprout/sprout/internal/features/proactivity/watchers"
	roles "github.com/dearsprout/sprout/internal/features/roles/contract"
	tooldata "github.com/dearsprout/sprout/internal/features/tool/contract"
	work "github.com/dearsprout/sprout/internal/features/work/contract"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
	permissions "github.com/dearsprout/sprout/internal/security/review/permission"
)

func (r *Tools) RegisterWatchers() {
	fields := []rttool.Field{rttool.Optional("name"), rttool.Optional("prompt"), rttool.Optional("match"), rttool.Optional("notification")}
	var script []rttool.Field
	if r.Scripts != nil {
		script = []rttool.Field{rttool.Optional("script_path"), {Name: "interval_seconds", Kind: "integer"}, {Name: "timeout_seconds", Kind: "integer"}}
		fields = append(fields, script...)
	}
	for _, op := range []string{"create", "update", "get", "list", "delete", "dry_run", "enable", "disable", "run", "list_runs"} {
		name := "watcher." + op
		args := []rttool.Field{rttool.Required("id")}
		mode := tooldata.Change
		switch op {
		case "create":
			args = fields
		case "update":
			args = append(args, fields...)
		case "list":
			mode = tooldata.Parallel
			args = nil
		case "get", "list_runs":
			mode = tooldata.Parallel
		case "dry_run":
			args = append([]rttool.Field{rttool.Optional("id"), {Name: "body", Kind: "string", Literal: true}}, script...)
		case "run":
			if r.Scripts == nil {
				continue
			}
		}
		policy := tooldata.Use(mode, tooldata.Shared, tooldata.Deferred, 130*time.Second, tooldata.Show(tooldata.Plain, "使用工具 "+name, tooldata.Generic, tooldata.NoActivity))
		e := roles.MakeEntry(name, "tools/watcher-"+strings.ReplaceAll(op, "_", "-"), policy, args, func(ctx context.Context, i roles.Invocation, a rttool.Arguments) (any, error) {
			return r.watcher(ctx, i, op, a)
		})
		e.Quoted = true
		if op == "run" {
			e.Allowed = func(w work.Work) bool { return w.InteractiveChat() }
		}
		if r.Scripts != nil && (op == "create" || op == "update" || op == "dry_run") {
			e.Resolve = func(a rttool.Arguments) (roles.Entry, rttool.Arguments, error) {
				resolved := e
				if scriptRequest(op, a) {
					resolved.Allowed = func(w work.Work) bool { return w.InteractiveChat() }
					resolved.Binding = tooldata.WatcherBinding
					resolved.Approval = func(ctx context.Context, w work.Work, call rttool.Call, args rttool.Arguments) (permissions.Action, error) {
						_, action, err := r.scriptPlan(ctx, roles.Invocation{Work: w, Call: call}, op, args)
						return action, err
					}
				}
				return resolved, a, nil
			}
		}
		r.Entries.Set(name, e)
	}
}

func scriptRequest(op string, a rttool.Arguments) bool {
	return a.Has("script_path") || a.Has("interval_seconds") || a.Has("timeout_seconds") || op == "update" && !a.Has("match") && !a.Has("notification")
}

func (r *Tools) scriptPlan(ctx context.Context, i roles.Invocation, op string, a rttool.Arguments) (data.Watcher, permissions.Action, error) {
	var action permissions.Action
	w := data.Watcher{ID: i.EffectID(), SessionID: i.SessionID, Trigger: "script", Enabled: true, Interval: 300, Timeout: 30}
	if !i.InteractiveChat() || r.Scripts == nil || a.Has("match") || a.Has("notification") || a.Has("body") {
		return w, action, rttool.InputError("请在前台聊天或通话中单独指定脚本。")
	}
	if op == "update" || op == "dry_run" && a.Has("id") {
		old, err := r.Watchers.Watcher(ctx, i.SessionID, a.Text("id"))
		if err != nil || old.Trigger != "script" {
			return w, action, rttool.InputError("找不到当前会话的脚本监听器。")
		}
		w = old
	}
	if a.Has("script_path") {
		w.ScriptPath = a.Text("script_path")
	}
	if a.Has("interval_seconds") {
		w.Interval = int(a.Integer("interval_seconds"))
	}
	if a.Has("timeout_seconds") {
		w.Timeout = int(a.Integer("timeout_seconds"))
	}
	if a.Has("name") {
		w.Name = a.Text("name")
	}
	if a.Has("prompt") {
		w.Prompt = a.Text("prompt")
	}
	if op != "dry_run" && (strings.TrimSpace(w.Name) == "" || strings.TrimSpace(w.Prompt) == "" || strings.ContainsRune(w.Prompt+w.Name, 0)) {
		return w, action, rttool.InputError("请填写 name 和 prompt。")
	}
	if w.Interval < 60 || int64(w.Interval) > int64((1<<63-1)/time.Second) || w.Timeout < 1 || w.Timeout > 120 {
		return w, action, rttool.InputError("检查间隔至少 60 秒，超时为 1 到 120 秒。")
	}
	script, err := r.Scripts.Host.ReadScript(w.ScriptPath)
	if err != nil {
		return w, action, rttool.InputError("请提供助理主目录内不超过 64 KiB 的 UTF-8 普通脚本文件，不含 NUL 或符号链接。")
	}
	w.Script = script
	w.SHA = fmt.Sprintf("%x", sha256.Sum256([]byte(script)))
	scope := "启用后会在后台反复运行。"
	if op == "dry_run" {
		scope = "本次仅试跑一次，不保存授权。创建并启用后会在后台反复运行。"
	}
	summary := fmt.Sprintf("%s每 %d 秒检查一次，超时 %d 秒。可联网，可读取助理主目录，仅可写入自己的状态目录。\n监听器 %s（%s）\n任务 %s\n脚本 %s\nSHA-256 %s\n%s", scope, w.Interval, w.Timeout, w.Name, w.ID, w.Prompt, w.ScriptPath, w.SHA, script)
	action = permissions.Action{Category: permissions.Exec, Name: i.Call.Name, Origin: "local", ScopeID: "exec", Sensitive: true, Summary: summary, Arguments: i.Call.Arguments,
		Key: fmt.Sprintf("%d:%s", i.Call.Step, i.Call.ID), ExecReview: permissions.ExecReview{Operation: summary, Scope: "watcher", State: scope}}
	action.Digest = action.WatcherDigest(i.SessionID, i.ID, action.Key)
	return w, action, nil
}

func (r *Tools) reviewedScript(ctx context.Context, i roles.Invocation, op string, a rttool.Arguments) (any, error) {
	w, action, err := r.scriptPlan(ctx, i, op, a)
	if err != nil {
		return nil, err
	}
	if action.Digest != i.Authorization.Digest || action.Key != i.Authorization.Key || !i.Authorization.WatcherReview() {
		return nil, rttool.InputError("脚本或设置已变化，请重新申请授权。")
	}
	revision, err := r.Scripts.Store.ConsumeWatcherReview(ctx, i.ID, action.Key, action.Digest)
	if err != nil {
		return nil, err
	}
	w.CreatedByWorkID = i.ID
	w.Authorization = w.Binding()
	if op == "dry_run" {
		return r.Scripts.Run(ctx, w, "dry_run", revision)
	}
	if op == "update" {
		w.NextRunAt = watchers.Next(w, time.Now())
		if err := r.Watchers.SaveWatcher(ctx, w, nil, nil, revision); err != nil {
			return nil, err
		}
		return r.Watchers.Watcher(ctx, w.SessionID, w.ID)
	}
	baseline, err := r.Scripts.Run(ctx, w, "baseline", revision)
	if err != nil {
		return nil, err
	}
	saved, err := r.Watchers.Watcher(ctx, w.SessionID, w.ID)
	return struct {
		data.Watcher
		Baseline data.WatcherResult `json:"baseline"`
	}{saved, baseline}, err
}

func (r *Tools) watcher(ctx context.Context, i roles.Invocation, op string, a rttool.Arguments) (any, error) {
	session, id := i.SessionID, a.Text("id")
	if session == "" {
		return nil, rttool.InputError("缺少会话。")
	}
	if (op == "create" || op == "update" || op == "dry_run") && scriptRequest(op, a) {
		return r.reviewedScript(ctx, i, op, a)
	}
	switch op {
	case "list":
		list, _, err := r.Watchers.Watchers(ctx, session)
		return list, err
	case "get":
		return r.Watchers.Watcher(ctx, session, id)
	case "delete":
		err := r.Watchers.DeleteWatcher(ctx, session, id, 0)
		return map[string]bool{"removed": err == nil}, err
	case "list_runs":
		if _, err := r.Watchers.Watcher(ctx, session, id); err != nil {
			return nil, err
		}
		return r.Watchers.WatcherRuns(ctx, session, id)
	case "enable", "disable", "run":
		w, err := r.Watchers.Watcher(ctx, session, id)
		if err != nil {
			return nil, err
		}
		if w.Trigger == "script" && op != "disable" && (r.Scripts == nil || !i.InteractiveChat()) {
			return nil, rttool.InputError("请在支持脚本的前台聊天或通话中操作。")
		}
		if op == "run" {
			if w.Trigger != "script" || !w.Enabled {
				return nil, rttool.InputError("只能立即运行已启用的脚本监听器。")
			}
			return r.Scripts.Run(ctx, w, "manual", 0)
		}
		if err := r.Watchers.SetWatcherEnabled(ctx, session, id, w.Revision, op == "enable"); err != nil {
			return nil, err
		}
		return r.Watchers.Watcher(ctx, session, id)
	case "dry_run":
		if id != "" && !a.Has("body") {
			w, err := r.Watchers.Watcher(ctx, session, id)
			if err != nil {
				return nil, err
			}
			if w.Trigger != "script" || r.Scripts == nil || !i.InteractiveChat() {
				return nil, rttool.InputError("请在前台试跑脚本，预览事件匹配请提供 body。")
			}
			return r.Scripts.Run(ctx, w, "dry_run", 0)
		}
		if !a.Has("body") {
			return nil, rttool.InputError("请提供事件正文、脚本路径或监听器编号。")
		}
		return r.Watchers.PreviewWatchers(ctx, session, id, a.Text("body"))
	}
	w := data.Watcher{ID: i.EffectID(), SessionID: session, Enabled: true, Trigger: "event"}
	if op == "update" {
		old, err := r.Watchers.Watcher(ctx, session, id)
		if err != nil {
			return nil, err
		}
		if old.Trigger != "event" {
			return nil, rttool.InputError("脚本监听器不能改为事件监听器。")
		}
		w = old
	}
	if a.Has("match") {
		w.Match = a.Text("match")
	}
	if a.Has("notification") {
		w.Notification = a.Text("notification")
	}
	if a.Has("name") {
		w.Name = a.Text("name")
	}
	if a.Has("prompt") {
		w.Prompt = a.Text("prompt")
	}
	if w.Name == "" {
		w.Name = w.Match
	}
	if w.Prompt == "" {
		w.Prompt = w.Notification
	}
	if strings.TrimSpace(w.Match) == "" || strings.TrimSpace(w.Notification) == "" || strings.ContainsRune(w.Notification+w.Match, 0) {
		return nil, rttool.InputError("事件监听请填写 match 和 notification。")
	}
	if err := r.Watchers.SaveWatcher(ctx, w, nil, nil, 0); err != nil {
		return nil, err
	}
	return r.Watchers.Watcher(ctx, session, w.ID)
}
