package activity

import (
	"encoding/json"
	"html"
	"regexp"
	"strings"
	"unicode/utf8"

	data "github.com/dearsprout/sprout/internal/features/activity/contract"
)

var (
	marker     = regexp.MustCompile(`(?s)\[\[[^\]]*(?:\]\]|$)|【[^】]*†[^】]*】|[^]*`)
	internalID = regexp.MustCompile(`(?i)(?:\b(?:work|agent|session|task|thread|call|widget|run|message)[_-]?id\s*[:=：]\s*|(?:work|agent|session|task|thread|call|widget|run|message)[_:-])[a-z0-9_-]+|u?[a-f0-9]{24,}|\b[a-f0-9]{8}-(?:[a-f0-9]{4}-){3}[a-f0-9]{12}\b`)
	markup     = regexp.MustCompile(`(?i)<[/!?a-z][^>]*>|\\+u003[cCeE]|&(?:lt|gt);|\\["']|[{}\[\]]\s*\\?"[^"]*"\s*[:,}]|[{}]`)
	jsonArray  = regexp.MustCompile(`(?i)\[\s*(?:"|(?:true|false|null|-?\d+(?:\.\d+)?)\s*,)`)
	fence      = regexp.MustCompile("(?s)```.*?(?:```|$)")
)

// Clean is applied to both model output and extracted, allowlisted evidence.
// Drop markup and serialized payloads before shortening so clipping cannot
// leave part of a credential, widget reference or internal identifier.
func Clean(s string, n int) string {
	if raw := strings.TrimSpace(s); (strings.HasPrefix(raw, "[") || strings.HasPrefix(raw, "{")) && json.Valid([]byte(raw)) {
		return ""
	}
	s = data.Safe(s, max(2048, n*4))
	s = marker.ReplaceAllString(html.UnescapeString(s), "")
	s = internalID.ReplaceAllString(s, "")
	s = fence.ReplaceAllString(s, "")
	var lines []string
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		if markup.MatchString(line) || jsonArray.MatchString(line) || strings.HasPrefix(line, `"`) && strings.Contains(line, `":`) ||
			strings.HasPrefix(line, "[内容截断]") || line == "[" || line == "]" {
			continue
		}
		lines = append(lines, line)
	}
	return short(strings.TrimSpace(strings.Join(lines, "\n")), n)
}

func short(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return strings.TrimSpace(string([]rune(s)[:n-1])) + "…"
}

func line(s string, n int) string {
	return strings.Join(strings.Fields(Clean(s, n)), " ")
}

// Summary keeps at most two sentences from the first visible paragraph.
// A list introduction without its list is not a useful closing sentence.
func Summary(s string) string {
	s = sentences(s, 2)
	switch {
	case strings.HasPrefix(s, "tool wire name collision:"):
		return "工具名称冲突，无法继续执行任务。"
	case strings.HasPrefix(s, "model recovery exhausted ("):
		return "模型调用重试后仍未成功，任务未完成。"
	case strings.HasPrefix(s, "model judgment safety_output:"):
		return "输出安全检查未能得到有效结果，任务未完成。"
	}
	if !strings.HasSuffix(s, "：") && !strings.HasSuffix(s, ":") {
		return s
	}
	s = strings.TrimSpace(strings.TrimRight(s, "：:"))
	if i := strings.LastIndexAny(s, "，,"); i > 0 && (strings.HasSuffix(s, "如下") || strings.HasSuffix(s, "几条")) {
		s = s[:i]
	}
	s = strings.TrimSpace(strings.TrimSuffix(s, "如下"))
	if s == "" {
		return ""
	}
	return s + "。"
}

func sentences(s string, limit int) string {
	s = Clean(strings.ReplaceAll(s, "\r\n", "\n"), 1200)
	s, _, _ = strings.Cut(s, "\n\n")
	s = short(strings.Join(strings.Fields(s), " "), 200)
	count, last := 0, 0
	for i, c := range s {
		end := i + utf8.RuneLen(c)
		if strings.ContainsRune("。！？!?", c) || c == '.' && (end == len(s) || s[end] == ' ') {
			count++
			last = end
			if count == limit {
				return s[:end]
			}
		}
	}
	if last > 0 && (strings.HasSuffix(s, "…") || strings.HasSuffix(s, "：") || strings.HasSuffix(s, ":")) {
		return s[:last]
	}
	return s
}

func first(values ...string) string {
	for _, s := range values {
		if strings.TrimSpace(s) != "" {
			return s
		}
	}
	return ""
}
