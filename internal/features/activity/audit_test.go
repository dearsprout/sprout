package activity

import (
	"strings"
	"testing"
)

func TestAuditDetailsKeepReasons(t *testing.T) {
	_, _, detail := auditSummary(fields{"reviews": fields{
		"content":  fields{"status": "improve", "issues": []any{"[需改进] " + strings.Repeat("字", 210) + "末尾", "[建议] 第二个问题"}},
		"security": fields{"status": "rejected", "issues": []any{"[必须修复] .sp-head { align-items: baseline } 发生重叠，password=privatevalue"}},
	}})
	for _, part := range []string{"末尾", "第二个问题", "align-items: baseline", "发生重叠"} {
		if !strings.Contains(detail, part) {
			t.Fatal(detail)
		}
	}
	if strings.Contains(detail, "privatevalue") {
		t.Fatal("secret retained")
	}
	_, _, detail = auditSummary(fields{"reviews": fields{"security": fields{"status": "rejected", "issues": []any{`[必须修复] {"foo":"private"}`}}}})
	if strings.HasSuffix(detail, "，") || strings.Contains(detail, "private") {
		t.Fatal(detail)
	}
}

func TestCSSAuditReason(t *testing.T) {
	if got := auditReason("第 10 行 html:root { background: transparent !important } 导致灰边"); !strings.Contains(got, "导致灰边") {
		t.Fatal(got)
	}
}

func TestWaivedContentSummary(t *testing.T) {
	title, _, detail := auditSummary(fields{"reviews": fields{"content": fields{"status": "waived"}, "security": fields{"status": "passed"}}})
	if title != "内容免复审，安全审查通过" || !strings.Contains(detail, "第二次提交") {
		t.Fatal(title, detail)
	}
}

func TestContentAdviceAndSecurityAreIndependent(t *testing.T) {
	reviews := fields{"content": fields{"status": "advisory", "issues": []any{"[P0] 核实缺失项"}}, "security": fields{"status": "passed"}}
	title, _, detail := auditSummary(fields{"reviews": reviews})
	if !strings.Contains(title, "建议") || !strings.Contains(detail, "[P0] 核实缺失项") {
		t.Fatal(title, detail)
	}
	reviews["security"] = fields{"status": "rejected", "issues": []any{"[必须修复] 越权"}}
	title, _, detail = auditSummary(fields{"reviews": reviews})
	if title != "审查未通过" || !strings.Contains(detail, "越权") {
		t.Fatal(title, detail)
	}
}
