package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	cc "github.com/dearsprout/sprout/internal/capabilities/connector"
	a "github.com/dearsprout/sprout/internal/features/roles/contract"
	tooldata "github.com/dearsprout/sprout/internal/features/tool/contract"
	w "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
	p "github.com/dearsprout/sprout/internal/security/review/permission"
)

type Store interface {
	PermissionPolicy(context.Context) (p.Snapshot, error)
	Approvals(context.Context, string, string, int) (p.ApprovalList, error)
	ActiveApprovals(context.Context, string) (p.ApprovalList, error)
	WindowGrants(context.Context, string) ([]p.WindowGrant, error)
	RevokeWindowGrant(context.Context, string, string) error
	BrowserGrants(context.Context, string) (p.BrowserGrantList, error)
	RevokeBrowserGrant(context.Context, string, string, int64) error
	Preapprovals(context.Context, string) ([]p.Grant, error)
	RevokePreapproval(context.Context, string, string) error
	RevokeOnce(context.Context, string, string, int64) error
	CancelPendingApproval(context.Context, string, string, int64) error
}

func normal(mode tooldata.Mode, title string) tooldata.Policy {
	return tooldata.Use(mode, tooldata.Foreground, tooldata.Deferred, tooldata.Standard, tooldata.Show(tooldata.Plain, title, tooldata.Generic, tooldata.NoActivity))
}

type catalog interface {
	IsBuiltin(string) bool
	HasDeviceConnectors(context.Context) bool
}

func Register(r *a.Registration, store Store, connectors catalog) {
	if store != nil {
		list := a.MakeEntry("permission.list", "tools/permission-list", normal(tooldata.Serial, "查看当前授权"), nil, func(ctx context.Context, i a.Invocation, _ rttool.Arguments) (any, error) {
			policy, err := store.PermissionPolicy(ctx)
			if err != nil {
				return nil, err
			}
			approvals, err := store.ActiveApprovals(ctx, i.SessionID)
			if err != nil {
				return nil, err
			}
			grants, err := store.BrowserGrants(ctx, i.SessionID)
			if err != nil {
				return nil, err
			}
			pre, err := store.Preapprovals(ctx, i.SessionID)
			if err != nil {
				return nil, err
			}
			windows, err := store.WindowGrants(ctx, i.SessionID)
			if err != nil {
				return nil, err
			}
			for j, g := range grants.Grants {
				if g.Origin != "*" {
					grants.Grants[j].Origin = p.Origin(g.Origin)
				}
			}
			return map[string]any{"level": policy.Defaults.Level, "pending": cards(approvals.Pending), "once": cards(approvals.Recent), "browser": grants, "windows": windows, "preapprovals": pre}, nil
		})
		list.Allowed = w.Work.ForegroundText
		r.Entries.Set(list.Spec.Name, list)
		history := a.MakeEntry("permission.list_history", "tools/permission-list-history", normal(tooldata.Serial, "查看审批记录"), []rttool.Field{rttool.Optional("before"), {Name: "limit", Kind: "integer"}}, func(ctx context.Context, i a.Invocation, args rttool.Arguments) (any, error) {
			limit := args.Integer("limit")
			if !args.Has("limit") {
				limit = 20
			}
			if limit < 1 || limit > 100 {
				return nil, rttool.InputError("每页可查 1 到 100 条审批记录。")
			}
			page, err := store.Approvals(ctx, i.SessionID, args.Text("before"), int(limit))
			if err != nil {
				return nil, err
			}
			return map[string]any{"items": cards(page.Recent), "next_cursor": page.NextCursor}, nil
		})
		history.Allowed = w.Work.ForegroundText
		r.Entries.Set(history.Spec.Name, history)
		revoke := a.MakeEntry("permission.revoke", "tools/permission-revoke", normal(tooldata.Change, "撤回授权"), []rttool.Field{{Name: "kind", Kind: "string", Required: true, Schema: map[string]any{"type": "string", "enum": []string{"preapproval", "window", "browser", "pending", "once"}}}, rttool.Required("id"), {Name: "revision", Kind: "integer"}}, func(ctx context.Context, i a.Invocation, args rttool.Arguments) (any, error) {
			id, rev := args.Text("id"), args.Integer("revision")
			var err error
			switch args.Text("kind") {
			case "preapproval":
				err = store.RevokePreapproval(ctx, i.SessionID, id)
			case "window":
				err = store.RevokeWindowGrant(ctx, i.SessionID, id)
			case "browser":
				err = store.RevokeBrowserGrant(ctx, i.SessionID, id, rev)
			case "pending":
				err = store.CancelPendingApproval(ctx, i.SessionID, id, rev)
			case "once":
				err = store.RevokeOnce(ctx, i.SessionID, id, rev)
			default:
				return nil, rttool.InputError("只能撤回已列出的授权或取消待确认申请。")
			}
			return map[string]bool{"revoked": err == nil}, err
		})
		revoke.Allowed = w.Work.ForegroundText
		r.Entries.Set(revoke.Spec.Name, revoke)
		pre := a.MakeEntry("permission.preapprove", "tools/permission-preapprove", normal(tooldata.Change, "申请提前审批"), []rttool.Field{
			{Name: "connector_id", Kind: "string", Required: true, Schema: map[string]any{"type": "string", "enum": []string{"apple_calendar", "apple_reminders", "apple_maps"}}},
			{Name: "command", Kind: "string", Required: true, Schema: map[string]any{"type": "string", "description": "后续 connector.invoke 的操作。日历 list_events、delete_event，提醒事项 list、complete、delete，地图 search、directions。"}},
			{Name: "arguments", Kind: "object", Required: true, Schema: map[string]any{"type": "object", "description": "后续操作的完整参数，仅限本轮相同目标的一次调用。"}},
			{Name: "ttl_seconds", Kind: "integer", Required: true, Schema: map[string]any{"type": "integer", "minimum": 1, "maximum": p.PreapprovalMaxSeconds}}}, func(ctx context.Context, i a.Invocation, _ rttool.Arguments) (any, error) {
			return map[string]any{"id": i.Authorization.Approval.ID, "work_id": i.ID, "expires_at": i.Authorization.Approval.DecidedAt.Add(time.Duration(i.Authorization.Preapproval.Seconds) * time.Second)}, nil
		})
		pre.Allowed = w.Work.MainText
		// All preapproval choices are device operations.
		pre.Discoverable = func(ctx context.Context) bool {
			return connectors != nil && connectors.HasDeviceConnectors(ctx)
		}
		pre.Approval = func(ctx context.Context, work w.Work, c rttool.Call, args rttool.Arguments) (p.Action, error) {
			return preapprove(ctx, r, work, c, args, connectors)
		}
		r.RegisterScreenOnly(pre)
	}
}

var sensitive = regexp.MustCompile(`(?i)bearer|passw|passwd|secret|credential|private|token|cookie|authorization|api[_-]?key|sk-|://|密码|密钥|令牌|口令|凭据|验证码|银行卡|@`)
var opaque = regexp.MustCompile(`(?i)[0-9]{5,}|[a-z0-9_-]{18,}`)
var safeLabel = regexp.MustCompile(`^[\p{Han}A-Za-z 0-9，。、！？（）“”·-]{1,160}$`)

// Keep plain presentation text only. Neither the raw summary nor command,
// path, query, credentials or connector arguments belong in an audit result.
func label(text, fallback string) string {
	if safeLabel.MatchString(text) && !sensitive.MatchString(text) && !opaque.MatchString(text) {
		return text
	}
	return fallback
}

func cards(items []p.Approval) []map[string]any {
	out := make([]map[string]any, 0, len(items))
	for _, v := range items {
		title, explanation := "操作审批", "仅对当时申请的操作有效。"
		switch v.Category {
		case p.Instance:
			switch v.Action {
			case "permission.preapprove":
				title = "申请提前审批"
			case "sprout.apply_update":
				title = "升级服务"
			case "sprout.restart":
				title = "重启服务"
			case "setup.set_model":
				title = "选择岗位模型"
			case "setup.install":
				title = "安装组件"
			case "sprout.set_config":
				title = "修改普通设置"
			}
		case p.Exec:
			title = "本机命令"
			explanation = "命令和工作目录已隐藏。"
		case p.Websites:
			title = "网站访问"
			explanation = "仅限本次审批所列的网站和操作。"
		case p.Connectors:
			title = "连接器操作"
			explanation = "账号和操作参数已隐藏。"
		}
		title = label(v.Title, title)
		explanation = label(v.Explanation, explanation)
		out = append(out, map[string]any{"id": v.ID, "revision": v.Revision, "work_id": v.WorkID, "title": title, "explanation": explanation, "category": v.Category, "decision": v.Decision, "status": v.Status, "created_at": v.CreatedAt, "expires_at": v.ExpiresAt, "decided_at": v.DecidedAt, "dispatch_expires_at": v.DispatchExpiresAt})
	}
	return out
}

func preapprove(ctx context.Context, r *a.Registration, work w.Work, c rttool.Call, args rttool.Arguments, connectors catalog) (p.Action, error) {
	seconds := args.Integer("ttl_seconds")
	if seconds <= 0 || seconds > p.PreapprovalMaxSeconds {
		return p.Action{}, rttool.InputError("有效期须为 1 到 600 秒。")
	}
	id, command := args.Text("connector_id"), args.Text("command")
	op := id + "." + command
	switch op {
	case "apple_calendar.list_events", "apple_calendar.delete_event", "apple_reminders.list", "apple_reminders.complete", "apple_reminders.delete", "apple_maps.search", "apple_maps.directions":
	default:
		return p.Action{}, rttool.InputError("该操作不能提前批准。")
	}
	var params map[string]any
	if len(args["arguments"]) > 1024 || json.Unmarshal(args["arguments"], &params) != nil || len(params) == 0 {
		return p.Action{}, rttool.InputError("请指定具体目标。")
	}
	input := cc.Invocation{Arguments: args["arguments"]}
	if input.ValidateBuiltin(strings.TrimPrefix(op, "apple_")) != nil || op == "apple_reminders.list" && params["listId"] == nil && params["query"] == nil || p.RequiresScreen(string(args["arguments"])) || sensitive.Match(args["arguments"]) {
		return p.Action{}, rttool.InputError("请指定具体且不含凭据的操作目标。")
	}
	entry, ok := r.Entries.Lookup("connector.invoke")
	if !ok || connectors == nil || !connectors.IsBuiltin(id) || entry.Approval == nil || !r.Available(entry, work) {
		return p.Action{}, rttool.InputError("本次任务无法使用该连接器。")
	}
	delete(args, "ttl_seconds")
	raw, _ := json.Marshal(args)
	call := rttool.Call{ToolCall: llm.ToolCall{Name: entry.Spec.Name, ID: c.ID, Arguments: string(raw)}, Step: c.Step}
	target, err := entry.Approval(ctx, work, call, args)
	if errors.Is(err, cc.ErrNoIPhone) {
		return p.Action{}, rttool.InputError(cc.ErrNoIPhone.Error())
	}
	if err != nil || target.Category != p.Connectors || target.Origin != id || target.ScreenOnly || target.ConnectorMode == p.Deny || target.Digest == [32]byte{} {
		return p.Action{}, rttool.InputError("连接器、目标或操作不可用，无法提前批准。")
	}
	text := fmt.Sprintf("仅限任务 %s，在确认后 %d 秒内执行一次 %s，参数 %s", work.ID, seconds, op, string(args["arguments"]))
	return a.InstanceCard(work, c, "提前批准一次操作", text, &p.Preapproval{Digest: target.Digest, Seconds: seconds, Target: op}), nil
}
