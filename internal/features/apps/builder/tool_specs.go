package builder

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	appsdata "github.com/dearsprout/sprout/internal/features/apps/contract"
	dynamicdata "github.com/dearsprout/sprout/internal/features/apps/dynamic/contract"
	icons "github.com/dearsprout/sprout/internal/features/icons"
	tooldata "github.com/dearsprout/sprout/internal/features/tool/contract"
	"github.com/dearsprout/sprout/internal/runtime/agent"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
)

type spec struct {
	name, description string
	timeout           time.Duration
	display           tooldata.Display
	fields            []rttool.Field
}

var dataKeys = []string{"records", "queries", "actions", "source"}
var designKeys = []string{"scene", "identity", "palette", "typography", "hero", "layout", "motion"}

func object(keys []string) map[string]any {
	props := map[string]any{}
	for _, k := range keys {
		props[k] = map[string]any{"type": "string", "minLength": 1}
	}
	return map[string]any{"type": "object", "properties": props, "required": keys, "additionalProperties": false}
}

func capabilityField() rttool.Field {
	return rttool.Field{Name: "capabilities", Kind: "object_array", Schema: map[string]any{"type": "array", "items": map[string]any{
		"type": "object", "additionalProperties": false, "required": []string{"action", "uses"},
		"properties": map[string]any{"action": map[string]string{"type": "string"}, "expects_action": map[string]string{"type": "string"}, "uses": map[string]any{"type": "array", "items": map[string]any{"type": "string", "enum": []string{"inference", "search", "fetch", "image", "task"}}}},
	}}}
}

func exitFields() []rttool.Field {
	return []rttool.Field{
		{Name: "status", Required: true, Kind: "string", Schema: map[string]any{"type": "string", "enum": []string{"success", "needs_user_input", "failure"}}},
		rttool.Required("summary"), rttool.Required("verification_notes"), rttool.Optional("question"), {Name: "options", Kind: "string_array", Schema: map[string]any{"type": "array", "minItems": 2, "maxItems": 4, "items": map[string]any{"type": "string", "maxLength": 120}}},
	}
}

func specs(optionalIcon bool) []spec {
	icon := rttool.Required("icon")
	if optionalIcon {
		icon = rttool.Optional("icon")
	}
	return []spec{
		{"file.read", "file-read", 3 * time.Minute, tooldata.Show(tooldata.Read, "读取", "正在读取文件", tooldata.NoActivity), []rttool.Field{rttool.Required("path"), {Name: "offset", Kind: "integer"}, {Name: "limit", Kind: "integer"}}},
		{"file.apply_patch", "file-apply-patch", 3 * time.Minute, tooldata.Show(tooldata.Edit, "批量操作", "正在处理文件", tooldata.NoActivity), []rttool.Field{rttool.RequiredLiteral("patch")}},
		{"tool.exec", "tool-exec", 3 * time.Minute, tooldata.Show(tooldata.Edit, "批量操作", "正在处理文件", tooldata.NoActivity), []rttool.Field{rttool.RequiredLiteral("code")}},
		{"file.write", "file-write", 3 * time.Minute, tooldata.Show(tooldata.Write, "写入", "正在写入文件", tooldata.NoActivity), []rttool.Field{rttool.Required("path"), rttool.RequiredLiteral("content"), rttool.Optional("mode")}},
		{"file.edit", "file-edit", 3 * time.Minute, tooldata.Show(tooldata.Edit, "修改", "正在修改文件", tooldata.NoActivity), []rttool.Field{rttool.Required("path"), {Name: "old_text", Kind: "string", Literal: true, Required: true, Alias: "old_string"}, {Name: "new_text", Kind: "string", Literal: true, Required: true, Alias: "new_string"}, {Name: "start_line", Kind: "integer", Positive: true}, {Name: "end_line", Kind: "integer", Positive: true}, {Name: "replace_all", Kind: "boolean"}}},
		{finalize, "app-builder-finalize-plan", 3 * time.Minute, tooldata.Show(tooldata.Plain, "保存搭建计划", "正在保存搭建计划", tooldata.NoActivity), []rttool.Field{icon, {Name: "data_plan", Kind: "object", Required: true, Schema: object(dataKeys)}, {Name: "design_brief", Kind: "object", Required: true, Schema: object(designKeys)}, capabilityField()}},
		{audit, "app-builder-audit", auditTimeout, tooldata.Show(tooldata.Audit, "检查应用页面", "正在检查应用页面", tooldata.NoActivity), []rttool.Field{
			{Name: "sample_state", Kind: "object", Schema: map[string]any{"type": "object", "description": "仅动态应用。用此 JSON 对象代替 state.json 试跑只读查询，补拍手机明暗两图。仅用于本次审计。"}},
			{Name: "sample_script", Kind: "string", Literal: true, Schema: map[string]any{"type": "string", "minLength": 1, "description": "仅静态应用。首次绘制确认后在隔离子文档内执行一次经典脚本（最多 64 KiB），例如填表并点击生成，再补拍手机明暗两图。仅用于本次审计。"}},
		}},
		{exit, "app-builder-exit", 3 * time.Minute, tooldata.Show(tooldata.Plain, "使用工具 app_builder.exit", tooldata.Generic, tooldata.NoActivity), exitFields()},
	}
}

func parsePlan(a rttool.Arguments, b appsdata.Build) (appsdata.Plan, error) {
	// Tool fields use snake_case. Publication metadata is part of the page contract.
	var input struct {
		appsdata.Plan
		Rules []struct {
			Action        string   `json:"action"`
			Uses          []string `json:"uses"`
			ExpectsAction string   `json:"expects_action"`
		} `json:"capabilities"`
	}
	d := json.NewDecoder(strings.NewReader(encode(a)))
	d.DisallowUnknownFields()
	if err := d.Decode(&input); err != nil {
		return appsdata.Plan{}, err
	}
	p := input.Plan
	for _, rule := range input.Rules {
		p.Capabilities = append(p.Capabilities, dynamicdata.Capability(rule))
	}
	if b.FromIdea && !a.Has("icon") {
		p.Icon = b.IdeaIcon
	}
	if (b.Brief.AppID == "" || a.Has("icon")) && !icons.Valid(p.Icon) {
		return p, errors.New("icon 必须是 references/app-icons.tsv 中的 name")
	}
	for _, group := range []struct {
		values map[string]string
		keys   []string
	}{{p.Data, dataKeys}, {p.Design, designKeys}} {
		if len(group.values) != len(group.keys) {
			return p, errors.New("按 schema 填全 data_plan 和 design_brief")
		}
		for _, key := range group.keys {
			if strings.TrimSpace(group.values[key]) == "" {
				return p, fmt.Errorf("缺少 %s", key)
			}
		}
	}
	if !a.Has("capabilities") {
		p.Capabilities = b.Defaults.Capabilities
	}
	if _, err := dynamicdata.NormalizeCapabilities(p.Capabilities); err != nil {
		return p, errors.New("请检查动作名、能力列表和回写动作")
	}
	if (b.FromIdea || b.Brief.Kind == "static") && len(p.Capabilities) > 0 {
		return p, errors.New("此应用不支持后台动作")
	}
	return p, nil
}

func parseExit(raw string, b appsdata.Build) (appsdata.Exit, error) {
	var out appsdata.Exit
	a, err := rttool.ParseArguments(exitFields(), raw)
	if err != nil {
		return out, err
	}
	if err = json.Unmarshal([]byte(raw), &out); err != nil {
		return out, err
	}
	if out.Status != "needs_user_input" && (a.Has("question") || a.Has("options")) {
		return out, errors.New("仅提问时可传 question 和 options")
	}
	switch out.Status {
	case "failure":
		var audit Report
		if b.Rejections == 1 && b.EditsSinceAudit == 0 && json.Unmarshal(b.Diagnostics, &audit) == nil &&
			len(audit.Errors) == 0 && audit.Reviews != nil && !audit.Reviews.passed() && !audit.Reviews.incomplete() {
			return out, errors.New("首次审查未通过且尚未修改源码，请先按 reviews 中的 [必须修复] 和 [需改进] 修复问题并重新调用 app_builder.audit")
		}
	case "needs_user_input":
		if b.Question != nil || b.Answer != "" || b.Brief.AppID != "" {
			return out, errors.New("只允许新建应用时提问一次")
		}
		if !appsdata.ValidText(strings.TrimSpace(out.Question), 500) || len(out.Options) < 2 || len(out.Options) > 4 {
			return out, errors.New("请提供一个问题和 2 到 4 个选项")
		}
		seen := map[string]bool{}
		for i, s := range out.Options {
			s = strings.TrimSpace(s)
			if !appsdata.ValidText(s, 120) || seen[s] {
				return out, errors.New("选项需简短且互不重复")
			}
			seen[s] = true
			out.Options[i] = s
		}
	case "success":
		if b.Plan == nil {
			return out, errors.New("尚未提交计划，请先调用 app_builder.finalize_plan")
		}
		var audit Report
		decoded := json.Unmarshal(b.Diagnostics, &audit) == nil
		if decoded && len(audit.Errors) > 0 {
			var hint strings.Builder
			hint.WriteString("最近一次 audit 仍有阻塞错误，请修复后重新 audit。")
			for i, issue := range audit.Errors {
				if i == 10 {
					fmt.Fprintf(&hint, "\n另有 %d 条，详见该次 audit 的 errors。", len(audit.Errors)-i)
					break
				}
				fmt.Fprintf(&hint, "\n- %.160s", issue)
			}
			return out, errors.New(hint.String())
		}
		if decoded && audit.Reviews != nil {
			if hint := audit.Reviews.hint(); hint != "" {
				return out, errors.New(hint)
			}
		}
		if b.AuditDigest == "" {
			return out, errors.New("尚未完成 audit，或 audit 后源码、计划或简报有变化，请对当前版本执行 audit")
		}
		if !decoded || !completeFrames(len(b.Images)) || len(audit.Frames) != len(b.Images) {
			return out, errors.New("截图不完整或与 audit 诊断不匹配，请重新 audit")
		}
		if !b.Reviewed() || audit.Reviews == nil {
			return out, errors.New("内容和安全审查尚未全部通过，请重新 audit")
		}
	default:
		return out, errors.New("无效退出状态")
	}
	return out, nil
}

func (x *run) validate(ctx context.Context, it agent.Item) (agent.Validation, error) {
	retry := func(msg string) (agent.Validation, error) { return agent.Validation{Hint: msg}, nil }
	if len(it.Calls()) != 1 || it.Calls()[0].Name != exit {
		return retry("请单独调用 app_builder.exit 提交结果")
	}
	if !x.Allowed(ctx, it.Calls()[0]) {
		return retry("exit 不可用")
	}
	out, err := parseExit(it.Calls()[0].Arguments, x.build)
	if err != nil {
		return retry(err.Error())
	}
	if out.Status == "success" {
		seq := x.build.InputSeq
		if err := x.refreshBrief(ctx); err != nil {
			return agent.Validation{}, &agent.PersistenceError{Cause: err}
		}
		if x.build.InputSeq != seq {
			return agent.Validation{}, agent.ErrInput
		}
		_, key, err := x.source()
		if err != nil || !matchesAudit(x.build, key) {
			return retry("文件已有变化，必须重新 audit")
		}
		if _, err := x.images(ctx); err != nil {
			b := x.build
			b.InvalidateAudit()
			if err := x.save(ctx, b); err != nil {
				return agent.Validation{}, err
			}
			return retry("截图不可用，请重新 audit")
		}
	}
	return agent.Validation{Structured: json.RawMessage(encode(out))}, nil
}

func Displays() tooldata.Displays {
	out := tooldata.Displays{}
	for _, s := range specs(false) {
		out[s.name] = s.display
	}
	return out
}
