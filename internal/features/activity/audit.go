package activity

import (
	"regexp"
	"strings"
)

var auditCSS = regexp.MustCompile(`\{\s*([a-zA-Z-]+\s*:[a-zA-Z0-9!#%.,;:() /_-]+)\}`)
var auditTag = regexp.MustCompile(`</?[a-zA-Z][a-zA-Z0-9-]*>`)

func auditReason(raw string) string {
	raw = auditCSS.ReplaceAllString(raw, "（$1）")
	raw = auditTag.ReplaceAllString(raw, "")
	return strings.TrimRight(Clean(raw, 16000), " ，,：:")
}

// Preserve the two independent verdicts without summarizing screenshots or source.
func auditSummary(out fields) (string, string, string) {
	reviews := object(out, "reviews")
	if reviews == nil {
		if errs, ok := out["errors"].([]any); ok && len(errs) > 0 {
			var reasons []string
			for _, v := range errs {
				msg, _ := v.(string)
				if reason := auditReason(msg); reason != "" {
					reasons = append(reasons, reason)
				}
			}
			return "页面检查未通过", "尚未进入双审", first(strings.Join(reasons, "\n"), "未返回可展示的错误说明")
		}
		return "", "", ""
	}
	title := "内容和安全审查通过"
	var labels, details []string
	incomplete, blocked, improve := false, false, false
	for i, key := range []string{"content", "security"} {
		name := []string{"内容", "安全"}[i]
		r := object(reviews, key)
		if key == "content" && value(r, "status") == "waived" {
			title = "内容免复审，安全审查通过"
			labels = append(labels, "内容免复审")
			details = append(details, "第二次提交，已免内容复审。")
			continue
		}
		if key == "content" && value(r, "status") == "advisory" {
			title = "内容有建议，安全审查通过"
			labels = append(labels, "内容建议")
			issues, _ := r["issues"].([]any)
			for _, issue := range issues {
				raw, _ := issue.(string)
				if text := auditReason(raw); text != "" {
					details = append(details, text)
				}
			}
			continue
		}
		if key == "content" && value(r, "status") == "unavailable" {
			title = "内容审查不可用，安全审查通过"
			labels = append(labels, "内容未核实")
			reason, _ := object(reviews, "unavailable")[name].(string)
			details = append(details, "内容审查"+first(auditReason(reason), "未返回有效结论")+"，由搭建者核实。")
			continue
		}
		var status, tag string
		switch value(r, "status") {
		case "passed":
			status, tag = "通过", "[建议]"
		case "improve":
			status, tag, improve = "需改进", "[需改进]", true
		case "rejected":
			status, tag, blocked = "未通过", "[必须修复]", true
		default:
			status, incomplete = "未完成", true
		}
		labels = append(labels, name+status)
		detail := name + "审查" + status
		if tag == "" {
			reason, _ := object(reviews, "unavailable")[name].(string)
			detail += "，" + first(auditReason(reason), "未返回有效结论")
		} else {
			issues, _ := r["issues"].([]any)
			var reasons []string
			for _, issue := range issues {
				raw, _ := issue.(string)
				for _, label := range []string{"[必须修复]", "[需改进]", "[建议]"} {
					if rest, ok := strings.CutPrefix(raw, label); ok {
						reason := auditReason(rest)
						if reason == "" {
							continue
						}
						if label != tag || label == "[建议]" {
							reason = strings.Trim(label, "[]") + "：" + reason
						}
						reasons = append(reasons, reason)
					}
				}
			}
			if len(reasons) > 0 {
				detail += "，" + strings.Join(reasons, "\n")
			} else if tag != "[建议]" {
				detail += "，未返回可展示的原因"
			}
		}
		details = append(details, detail)
	}
	switch {
	case incomplete:
		title = "审查未完成"
	case blocked:
		title = "审查未通过"
	case improve && reviews["releasedWithImprovements"] == true:
		title = "复审放行，保留改进建议"
	case improve:
		title = "审查需改进"
	}
	return title, strings.Join(labels, " · "), strings.Join(details, "\n\n")
}
