package activity

import (
	"fmt"
	"path"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"
)

// Preserve numeric check results and line references without exposing source text.
func batchChecks(result fields) []string {
	labels := map[string]string{"total": "总数", "lines": "行数", "removed": "移除", "changed": "变更", "matches": "匹配", "hits": "命中", "bad": "异常", "finalDepth": "最终层级", "braces": "括号差值", "stale": "存在旧内容", "count": "数量", "errors": "错误"}
	var checks []string
	for key, v := range result {
		label := labels[key]
		switch x := v.(type) {
		case bool, float64:
			if label != "" {
				checks = append(checks, fmt.Sprintf("%s：%v", label, x))
			}
		case []any:
			var lines []string
			for _, row := range x {
				pair, ok := row.([]any)
				if !ok || len(pair) < 2 {
					break
				}
				n, ok := pair[0].(float64)
				if !ok || n < 1 || n > 10000000 || float64(int(n)) != n {
					break
				}
				lines = append(lines, fmt.Sprint(int(n)))
				if len(lines) == 12 {
					break
				}
			}
			if len(lines) > 0 {
				suffix := ""
				if len(lines) < len(x) {
					suffix = fmt.Sprintf(" 等 %d 处", len(x))
				}
				checks = append(checks, "位置：第 "+strings.Join(lines, "、")+" 行"+suffix)
			} else if label != "" && key != "hits" {
				checks = append(checks, fmt.Sprintf("%s：%d 项", label, len(x)))
			}
		}
	}
	sort.Strings(checks)
	return checks
}

func batchReceipt(out fields) (string, string, string) {
	ops, _ := out["operations"].([]any)
	verbs := map[string]string{"read": "读取", "edit": "修改", "write": "写入", "add": "新增", "delete": "删除"}
	var names, items []string
	seen := map[string]bool{}
	var reads int
	for _, raw := range ops {
		op, _ := raw.(string)
		kind, file, ok := strings.Cut(op, " ")
		if !ok || verbs[kind] == "" || file == "" {
			return "", "", ""
		}
		if kind == "read" {
			reads++
		}
		name := line(path.Base(file), 60)
		if name == "" {
			name = "文件"
		}
		if !seen[file] {
			names = append(names, name)
			seen[file] = true
		}
		items = append(items, verbs[kind]+" "+name)
	}
	if len(items) == 0 {
		return "", "", ""
	}
	title := items[0]
	if len(items) > 1 {
		verb := "修改"
		if reads == len(items) {
			verb = "读取"
		} else if reads > 0 {
			verb = "读写"
		}
		title = verb + " " + strings.Join(names[:min(2, len(names))], "、")
		if len(names) > 2 {
			title += fmt.Sprintf(" 等 %d 个文件", len(names))
		}
	}
	summary := fmt.Sprintf("读取 %d 次，变更 %d 次", reads, len(items)-reads)
	if missing, ok := out["missing"].([]any); ok && len(missing) > 0 && len(missing) <= reads {
		summary = fmt.Sprintf("读取成功 %d 次，未找到 %d 次，变更 %d 次", reads-len(missing), len(missing), len(items)-reads)
		for _, raw := range missing {
			if file, ok := raw.(string); ok {
				items = append(items, "未找到 "+line(path.Base(file), 60))
			}
		}
	}
	result, _ := out["result"].(fields)
	if hits, ok := result["hits"].([]any); ok {
		summary += fmt.Sprintf("，返回 %d 处匹配", len(hits))
	}
	detail := strings.Join(items, "\n") + "\n\n" + summary
	if checks := batchChecks(result); len(checks) > 0 {
		detail += "\n\n" + strings.Join(checks, "\n")
	}
	return short(title, 60), summary, detail
}

var diskSize = regexp.MustCompile(`^[0-9]+([.][0-9]+)?[KMGTPE]i?B?$`)

// Command streams can contain credentials. Only expose receipt metadata.
func commandReceipt(a, out fields) string {
	code, ok := out["exitCode"].(float64)
	if !ok {
		return ""
	}
	parts := []string{}
	stdout, _ := out["stdout"].(string)
	cmd, _ := a["command"].(string)
	words := strings.Fields(cmd)
	if len(words) > 0 && !strings.ContainsAny(cmd, "|;&<>\n$`") && out["truncated"] != true {
		switch path.Base(words[0]) {
		case "df":
			rows := strings.Split(strings.TrimSpace(stdout), "\n")
			if code == 0 && len(rows) == 2 && strings.HasPrefix(rows[0], "Filesystem") {
				v := strings.Fields(rows[1])
				if len(v) >= 5 && diskSize.MatchString(v[1]) && diskSize.MatchString(v[3]) {
					parts = append(parts, "可用 "+v[3]+"，总计 "+v[1])
				}
			}
		case "rg", "grep":
			if code == 1 {
				parts = append(parts, "未找到匹配")
			} else if code == 0 {
				parts = append(parts, "找到匹配")
			}
		case "go":
			if len(words) > 1 && words[1] == "test" {
				passed, failed := 0, 0
				for _, row := range strings.Split(stdout, "\n") {
					if strings.HasPrefix(row, "ok  \t") {
						passed++
					}
					if strings.HasPrefix(row, "FAIL\t") {
						failed++
					}
				}
				if passed+failed > 0 {
					parts = append(parts, fmt.Sprintf("%d 个包通过，%d 个包失败", passed, failed))
				}
			}
		case "git":
			if len(words) > 1 && words[1] == "diff" && code == 0 && stdout != "" {
				parts = append(parts, "检测到差异")
			}
		}
	}
	if code != 0 {
		stderr, _ := out["stderr"].(string)
		switch {
		case strings.Contains(stderr, "Permission denied"):
			parts = append(parts, "权限不足")
		case strings.Contains(stderr, "No such file or directory"):
			parts = append(parts, "文件或目录不存在")
		case strings.Contains(stderr, "command not found"):
			parts = append(parts, "找不到命令")
		case strings.Contains(stderr, "No space left on device"):
			parts = append(parts, "磁盘空间不足")
		}
	}
	parts = append(parts, fmt.Sprintf("退出码 %g", code))
	if out["truncated"] == true {
		parts = append(parts, "输出已截断")
	}
	for _, stream := range []string{"stdout", "stderr"} {
		text, _ := out[stream].(string)
		if text == "" {
			continue
		}
		label := "标准输出"
		if stream == "stderr" {
			label = "错误流"
		}
		parts = append(parts, fmt.Sprintf("%s %d 行", label, strings.Count(strings.TrimSuffix(text, "\n"), "\n")+1))
	}
	if ms, ok := out["durationMs"].(float64); ok {
		parts = append(parts, fmt.Sprintf("耗时 %g 毫秒", ms))
	}
	return strings.Join(parts, "，")
}

func fileReceipt(name string, a fields, raw string) string {
	switch name {
	case "file.read":
		return fmt.Sprintf("返回 %d 个字符", utf8.RuneCountInString(raw))
	case "file.write":
		if v, ok := a["content"].(string); ok {
			return fmt.Sprintf("写入 %d 个字符", utf8.RuneCountInString(v))
		}
	case "file.edit":
		if start, ok := a["start_line"].(float64); ok && start > 0 {
			if end, ok := a["end_line"].(float64); ok && end >= start {
				return fmt.Sprintf("修改第 %g 至 %g 行", start, end)
			}
		}
		if old, ok := a["old_text"].(string); ok && old != "" {
			if v, ok := a["new_text"].(string); ok {
				return fmt.Sprintf("每处替换 %d 个字符为 %d 个字符", utf8.RuneCountInString(old), utf8.RuneCountInString(v))
			}
		}
		return "已修改文件"
	}
	return ""
}
