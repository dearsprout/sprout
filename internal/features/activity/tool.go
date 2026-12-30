package activity

import (
	"fmt"
	"net/url"
	"path"
	"strings"
	"unicode/utf8"

	data "github.com/dearsprout/sprout/internal/features/activity/contract"
	tooldata "github.com/dearsprout/sprout/internal/features/tool/contract"
)

type fields = map[string]any

func value(m fields, keys ...string) string {
	for _, key := range keys {
		if s, ok := m[key].(string); ok {
			if text := line(s, 120); text != "" {
				return text
			}
		}
	}
	return ""
}

func object(m fields, key string) fields {
	nested, _ := m[key].(fields)
	return nested
}

func domain(values ...string) string {
	for _, s := range values {
		if u, err := url.Parse(s); err == nil && u.Hostname() != "" {
			return u.Hostname()
		}
	}
	return ""
}

var connectors = map[string]string{
	"apple_calendar": "日历", "apple_maps": "地图", "apple_reminders": "提醒事项", "zhihu": "知乎", "weread": "微信读书",
	"ctrip": "携程", "netease_music": "网易云音乐", "github": "GitHub", "mail": "邮箱",
}
var commands = map[string]string{
	"list_events": "日程", "current_location": "当前位置", "search": "搜索结果", "query": "查询结果",
	"notebooks": "笔记本", "shelf": "书架", "stats": "阅读统计", "followees": "关注列表", "hot_list": "热榜",
}

func describe(t data.Tool, a, out fields) (string, []string) {
	file := value(a, "path", "file_path", "filename", "file")
	name := ""
	if file != "" {
		name = path.Base(file)
	}
	query := first(value(a, "query", "pattern", "keyword"), value(object(a, "primary_query"), "query"), value(object(a, "arguments"), "query", "keyword"))
	host := domain(value(a, "url", "url_id"), value(out, "url"), value(object(out, "page"), "url"), value(object(out, "run"), "url"))
	title := value(a, "title", "display_text")
	connector := value(a, "connector_id")
	connector = first(connectors[connector], connector, "连接器")
	var facts []string
	add := func(k, s string) {
		if s != "" {
			facts = append(facts, "- "+k+"："+short(s, 100))
		}
	}
	add("文件", file)
	add("关键词", query)
	add("网站", host)
	add("标题", title)
	add("时间规则", value(a, "expression"))
	var label string
	switch t.Display.Style {
	case tooldata.Resume:
		label = t.Display.Title
		if out["resumed"] == true && t.Status == "completed" {
			label = "恢复原任务"
		}
	case tooldata.Read, tooldata.ReadResource:
		label = t.Display.Title + " " + first(name, value(a, "id"), "文件内容")
	case tooldata.Write:
		label = t.Display.Title + " " + first(name, "文件")
	case tooldata.Edit:
		label = t.Display.Title + " " + first(name, "文件")
	case tooldata.Command:
		label = t.Display.Title
		add("工作目录", first(value(out, "cwd"), value(a, "workdir")))
	case tooldata.WebSearch, tooldata.Search:
		label = t.Display.Title
		if query != "" {
			label += "：" + query
		} else if t.Display.Style == tooldata.WebSearch {
			label += "网页"
		}
	case tooldata.Open:
		label = t.Display.Title + " " + first(host, value(out, "title"), "网页")
	case tooldata.Find:
		label = "在" + first(host, "网页") + "中" + t.Display.Title + " " + query
	case tooldata.Act:
		label = first(value(a, "intent"), t.Display.Title+" "+first(host, "当前网页"))
	case tooldata.Tabs:
		switch value(a, "kind") {
		case "close":
			label = "关闭标签页"
		case "switch", "select":
			label = "切换标签页"
		default:
			label = t.Display.Title
			if host != "" {
				label = "打开 " + host
			}
		}
	case tooldata.Skill:
		label = t.Display.Title + " " + value(a, "id", "name")
	case tooldata.Load:
		paths, _ := a["paths"].([]any)
		var names []string
		for _, p := range paths {
			if s, ok := p.(string); ok {
				names = append(names, line(s, 40))
			}
			if len(names) == 4 {
				break
			}
		}
		label = t.Display.Title + " " + strings.Join(names, "、")
	case tooldata.Commands:
		label = "查看" + connector + t.Display.Title
	case tooldata.Connect:
		label = t.Display.Title + connector
	case tooldata.Accounts:
		label = "查看" + connector + t.Display.Title
	case tooldata.Invoke:
		cmd := value(a, "command")
		label = t.Display.Title + connector + first(commands[cmd], "数据")
		if query != "" {
			label = connector + "查询：" + query
		}
		add("服务", connector)
		add("操作", commands[cmd])
		if offset, ok := object(a, "arguments")["offset"].(float64); ok {
			add("起始位置", fmt.Sprint(offset))
			if offset > 0 {
				label += fmt.Sprintf("（从第 %g 项起）", offset+1)
			}
		}
	case tooldata.Card:
		label = t.Display.Title + " " + title
	case tooldata.CardContent:
		label = t.Display.Title + " " + value(out, "display_text")

	default:
		label = first(t.Display.Title, "使用工具 "+line(t.Name, 48))
		if title != "" {
			label += "：" + title
		}
	}
	return short(strings.TrimSpace(label), 72), facts
}

// Only result summaries are projected. In particular do not reproduce file
// bodies, commands, tool schemas, raw browser pages or connector arguments.
func resultText(style tooldata.Style, raw string, v any, parsed bool) string {
	if !parsed {
		if style == tooldata.Load {
			return line(strings.SplitN(raw, "Full schemas:", 2)[0], 120)
		}
		if style == tooldata.Read {
			return fmt.Sprintf("读取了 %d 个字符", utf8.RuneCountInString(raw))
		}
		return line(raw, 240)
	}
	switch x := v.(type) {
	case fields:
		if msg := first(value(x, "error"), value(object(x, "error"), "message"), value(x, "summary", "message", "reason", "notice")); msg != "" {
			return msg
		}
		if code, ok := x["exitCode"].(float64); ok {
			return fmt.Sprintf("退出码 %g", code)
		}
		for _, k := range []string{"results", "items", "posts", "matches", "options", "events", "tabs", "files", "goals"} {
			if items, ok := x[k].([]any); ok {
				msg := fmt.Sprintf("返回 %d 项", len(items))
				if len(items) > 0 {
					item, _ := items[0].(fields)
					if title := value(item, "title", "name"); title != "" {
						msg += "，首项为" + title
					}
				}
				return msg
			}
		}
		if title := first(value(x, "title", "name", "markdown", "path"), value(object(x, "page"), "title")); title != "" {
			return title
		}
		if body, ok := x["body"].(string); ok {
			return fmt.Sprintf("读取了 %d 个字符", utf8.RuneCountInString(body))
		}
	case []any:
		return fmt.Sprintf("返回 %d 项", len(x))
	case string:
		return line(x, 240)
	}
	return ""
}

func toolStep(t data.Tool, w data.Work, sec data.Section) (data.Step, string) {
	args, _ := data.RedactedJSON(t.Arguments)
	a, _ := args.(fields)
	v, parsed := data.RedactedJSON(t.Output)
	out, _ := v.(fields)
	title, facts := describe(t, a, out)
	if !t.HasOutput && t.Display.Style == tooldata.Audit && w.Current != nil && w.Current.Phase == "审查" {
		title = w.Current.Label
	}
	status, subtitle, result := "running", "正在执行", ""
	if t.HasOutput {
		status, subtitle = "success", "已完成"
		result = resultText(t.Display.Style, t.Output, v, parsed)
		if t.Status != "completed" {
			status = "failed"
			if !parsed {
				result = line(t.Output, 120)
			}
			if t.Status == "unknown" {
				result = "执行结果未确认，请核对后再试"
			}
			subtitle = "失败：" + short(first(result, "未能完成这一步"), 64)
		}
	} else if !w.Active() {
		status, subtitle = "failed", "失败：已中断，未收到结果"
	}
	if len(facts) == 0 {
		facts = append(facts, "- 操作："+title)
	}
	report := strings.Join(facts, "\n") + "\n\n**结果**　" + first(result, subtitle)
	step := newStep(t.ID, w, sec, t.Created, status, title, subtitle, report)
	step.Summarize = status != "running" && t.Status != "unknown" && t.HasOutput
	var child string
	switch t.Display.Style {
	case tooldata.Resume:
		if status == "success" && out["resumed"] == true {
			child, _ = out["id"].(string)
		}
	case tooldata.Dispatch:
		if status == "success" {
			child, _ = out["id"].(string)
			if child == "" {
				child, _ = out["build_id"].(string)
			}
		}
	}
	return step, child
}
