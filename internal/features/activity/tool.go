package activity

import (
	"fmt"
	"net/url"
	"path"
	"slices"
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

// Only display a short purpose or a known operation, never shell arguments.
func commandTitle(a fields, fallback string) string {
	cmd, _ := a["command"].(string)
	purpose, _ := a["purpose"].(string)
	purpose = strings.TrimSpace(purpose)
	if purpose != "" && utf8.RuneCountInString(purpose) <= 40 && !strings.Contains(cmd, purpose) &&
		!strings.ContainsAny(purpose, "\r\n/\\$|`<>=;&@[]:") && line(purpose, 40) == purpose {
		return purpose
	}
	words := strings.Fields(cmd)
	if len(words) > 0 {
		switch path.Base(words[0]) {
		case "go":
			if len(words) > 1 && words[1] == "test" {
				return "运行 Go 测试"
			}
		case "df":
			return "查看磁盘空间"
		case "du":
			return "统计存储占用"
		case "ls":
			return "查看目录内容"
		case "find":
			return "查找文件"
		case "rg", "grep":
			return "搜索文本"
		case "python", "python3":
			return "运行 Python"
		case "git":
			if len(words) > 1 {
				switch words[1] {
				case "status":
					return "查看仓库状态"
				case "diff":
					return "对比代码改动"
				case "log":
					return "查看提交记录"
				}
			}
		}
	}
	return fallback
}

var commands = map[string]string{
	"list_events": "日程", "current_location": "当前位置", "search": "搜索结果", "query": "查询结果",
	"notebooks": "笔记本", "shelf": "书架", "stats": "阅读统计", "followees": "关注列表", "hot_list": "热榜",
}

func describe(t data.Tool, a, out fields) (string, []string) {
	file := value(a, "path", "file_path", "filename", "file")
	if strings.HasPrefix(file, "apps//") {
		file = strings.TrimPrefix(file, "apps//")
	}
	name := ""
	if file != "" {
		name = path.Base(file)
		if raw, ok := a["path"].(string); ok && name != "." {
			name = line(path.Base(raw), 60)
		}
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
		label = commandTitle(a, t.Display.Title)
		add("用途", label)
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

// Sanitize before selecting excerpts so a cut cannot expose part of a secret.
func receiptText(s string) string {
	return Clean(s, max(300, len(s)))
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
		return receiptText(raw)
	}
	switch x := v.(type) {
	case fields:
		var messages []string
		for _, key := range []string{"error", "summary", "message", "reason", "notice"} {
			raw, _ := x[key].(string)
			if key == "error" && raw == "" {
				raw, _ = object(x, key)["message"].(string)
			}
			if msg := receiptText(raw); msg != "" && !slices.Contains(messages, msg) {
				messages = append(messages, msg)
			}
		}
		if len(messages) > 0 {
			return strings.Join(messages, "\n\n")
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
		if markdown, ok := x["markdown"].(string); ok && markdown != "" && style != tooldata.Read && style != tooldata.Open {
			return receiptText(markdown)
		}
		for _, key := range []string{"title", "name", "path"} {
			if text, ok := x[key].(string); ok && text != "" {
				return receiptText(text)
			}
		}
		if title, _ := object(x, "page")["title"].(string); title != "" {
			return receiptText(title)
		}
		if body, ok := x["body"].(string); ok {
			return fmt.Sprintf("读取了 %d 个字符", utf8.RuneCountInString(body))
		}
	case []any:
		return fmt.Sprintf("返回 %d 项", len(x))
	case string:
		return receiptText(x)
	}
	return ""
}

// Preserve the delegated text independently of the short list title.
func taskText(s string) string {
	if s == "" {
		return ""
	}
	return strings.TrimSpace(internalID.ReplaceAllString(marker.ReplaceAllString(data.Safe(s, len(s)*2+32), ""), ""))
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
				result = receiptText(t.Output)
			}
			if t.Status == "unknown" {
				result = "执行结果未确认，请核对后再试"
			}
			subtitle = "失败：" + short(first(result, "未能完成这一步"), 64)
		}
	} else if !w.Active() {
		status, subtitle = "failed", "失败：已中断，未收到结果"
	}
	fixedReceipt := false
	if status == "success" {
		if summary := fileReceipt(t.Name, a, t.Output); summary != "" {
			subtitle, result = summary, summary
			fixedReceipt = true
		}
	}
	if t.Display.Style == tooldata.Command && t.HasOutput && t.Status != "unknown" {
		if summary := commandReceipt(a, out); summary != "" {
			result, subtitle = summary, short(summary, 80)
			fixedReceipt = true
			if status == "failed" {
				subtitle = short("失败："+summary, 80)
			}
		}
	}
	if len(facts) == 0 {
		facts = append(facts, "- 操作："+title)
	}
	body := first(result, subtitle)
	// Keep the outcome as well as the opening context in long receipts.
	if r := []rune(body); len(r) > 300 {
		body = string(r[:200]) + " … " + string(r[len(r)-97:])
	}
	report := short(strings.Join(facts, "\n"), 388-utf8.RuneCountInString(body)) + "\n\n**结果**　" + body
	step := newStep(t.ID, w, sec, t.Created, status, title, subtitle, report)
	if status == "success" && (t.Name == "tool.exec" || t.Name == "file.apply_patch") {
		if title, summary, report := batchReceipt(out); title != "" {
			batch := newStep(t.ID, w, sec, t.Created, status, title, summary, report)
			batch.Summarize = longDetail(report)
			return batch, ""
		}
	}
	combined := t.Name == "app_builder.exit" && a["audit_and_submit"] == true
	if combined && t.HasOutput && t.Status == "completed" && out["status"] == "success" {
		summary, _ := out["summary"].(string)
		return newStep(t.ID, w, sec, t.Created, status, "检查通过，已提交修改", "页面检查和安全审查完成", auditReason(summary)), ""
	}
	if t.HasOutput && (t.Display.Style == tooldata.Audit || combined) {
		if conclusion, summary, detail := auditSummary(out); conclusion != "" {
			return newStep(t.ID, w, sec, t.Created, status, conclusion, summary, detail), ""
		}
	}
	step.IsCommand = t.Display.Style == tooldata.Command
	step.Summarize = (!fixedReceipt || longDetail(report)) && status != "running" && t.Status != "unknown" && t.HasOutput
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
	if t.Display.Style == tooldata.Dispatch || t.Display.Style == tooldata.Resume {
		for _, key := range []string{"task", "request", "mission", "message"} {
			raw, _ := a[key].(string)
			if text := taskText(raw); text != "" {
				step.Report = text
				if child == "" {
					step.Report += "\n\n**结果**　" + body
				}
				step.Summarize = false
				break
			}
		}
	}
	return step, child
}
