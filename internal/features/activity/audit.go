package activity

import "strings"

// Preserve the two independent verdicts without summarizing screenshots or source.
func auditSummary(out fields) (string, string, string) {
	reviews := object(out, "reviews")
	if reviews == nil {
		if errs, ok := out["errors"].([]any); ok && len(errs) > 0 {
			if msg, ok := errs[0].(string); ok {
				return "页面检查未通过", "尚未进入双审", line(msg, 180)
			}
		}
		return "", "", ""
	}
	title := "内容和安全审查通过"
	var labels, details []string
	incomplete, blocked, improve := false, false, false
	for i, key := range []string{"content", "security"} {
		name := []string{"内容", "安全"}[i]
		r := object(reviews, key)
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
			detail += "，" + first(value(object(reviews, "unavailable"), name), "未返回有效结论")
		} else {
			issues, _ := r["issues"].([]any)
			for _, issue := range issues {
				raw, _ := issue.(string)
				if rest, ok := strings.CutPrefix(raw, tag); ok {
					if tag == "[建议]" {
						detail += "，建议"
					} else {
						detail += "，"
					}
					detail += line(strings.TrimSpace(rest), 160)
					break
				}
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
