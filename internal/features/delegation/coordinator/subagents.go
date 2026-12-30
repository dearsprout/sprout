package coordinator

import (
	"context"
	"strings"
	"unicode"
	"unicode/utf8"

	delegationdata "github.com/dearsprout/sprout/internal/features/delegation/contract"
	tooldata "github.com/dearsprout/sprout/internal/features/tool/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
)

// Tool receives validated arguments. The registry owns visibility and safety checks.
type Tool struct {
	Name   string
	Prompt string
	Policy tooldata.Policy
	Fields []rttool.Field
	Run    func(context.Context, workdata.Work, string, rttool.Arguments) (any, error)
}

func TitleField() rttool.Field {
	f := rttool.Required("title")
	f.Schema = map[string]any{"type": "string", "description": "一句话任务标题，最多 60 个字符。", "minLength": 1, "maxLength": delegationdata.TitleLimit}
	return f
}

// TaskArguments is shared by admission and recovery of all three dispatch tools.
func TaskArguments(fields []rttool.Field, call rttool.Call) (rttool.Arguments, error) {
	a, err := rttool.DecodeArguments(call.Arguments, rttool.MaxToolArguments)
	if err != nil {
		return nil, err
	}
	title := strings.TrimSpace(a.Text("title"))
	if title == "" || strings.ContainsFunc(title, unicode.IsControl) || utf8.RuneCountInString(title) > delegationdata.TitleLimit {
		return nil, rttool.InputError("title 必须是非空的单行任务标题，最多 60 个字符。")
	}
	return rttool.ValidateArguments(fields, a)
}

func Tools(c Coordinator) []Tool {
	id := rttool.Optional("id")
	id.Schema = map[string]any{"type": "string", "description": "子任务编号。填写时查看该任务的当前进度、步骤时间线、说明和结果。"}
	return []Tool{
		{"subagent.spawn", "tools/subagent-spawn", tooldata.Use(tooldata.Change, tooldata.Coordinator, tooldata.Deferred, tooldata.Standard, tooldata.Show(tooldata.Dispatch, "派出子任务", tooldata.Generic, tooldata.NoActivity)), []rttool.Field{TitleField(), rttool.Required("task")}, func(ctx context.Context, w workdata.Work, effect string, a rttool.Arguments) (any, error) {
			return c.Spawn(ctx, w, workdata.Submission{ID: effect, Kind: workdata.KindSubagent, ParentID: w.ID, DelegationTitle: strings.TrimSpace(a.Text("title")), Text: a.Text("task"), Model: w.Model}.InScope(w.ScopeID()))
		}},
		{"subagent.list", "tools/subagent-list", tooldata.Use(tooldata.Parallel, tooldata.Coordinator, tooldata.Deferred, tooldata.Standard, tooldata.Show(tooldata.Plain, "查看子任务进度", tooldata.Generic, tooldata.NoActivity)), []rttool.Field{id}, func(ctx context.Context, w workdata.Work, _ string, a rttool.Arguments) (any, error) {
			if a.Has("id") {
				return c.Detail(ctx, w, strings.TrimSpace(a.Text("id")))
			}
			return c.List(ctx, w)
		}},
		{"subagent.send", "tools/subagent-send", tooldata.Use(tooldata.Change, tooldata.Coordinator, tooldata.Deferred, tooldata.Standard, tooldata.Show(tooldata.Resume, "补充子任务说明", tooldata.Generic, tooldata.NoActivity)), []rttool.Field{rttool.Required("id"), rttool.Required("message")}, func(ctx context.Context, w workdata.Work, effect string, a rttool.Arguments) (any, error) {
			child, err := c.Send(ctx, w, a.Text("id"), effect, a.Text("message"))
			if err != nil {
				return nil, err
			}
			return Receipt(child, effect), nil
		}},
		{"subagent.close", "tools/subagent-close", tooldata.Use(tooldata.Change, tooldata.Coordinator, tooldata.Deferred, tooldata.Standard, tooldata.Show(tooldata.Plain, "停止子任务", tooldata.Generic, tooldata.NoActivity)), []rttool.Field{rttool.Required("id")}, func(ctx context.Context, w workdata.Work, _ string, a rttool.Arguments) (any, error) {
			err := c.Close(ctx, w, a.Text("id"))
			return map[string]any{"id": a.Text("id"), "closed": err == nil}, err
		}},
	}
}
