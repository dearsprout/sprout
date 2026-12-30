package roles

import (
	"strings"
	"testing"
	"unicode/utf8"

	browserreportdata "github.com/dearsprout/sprout/internal/features/browser/report/contract"
	permissions "github.com/dearsprout/sprout/internal/security/review/permission"
)

func TestApprovalText(t *testing.T) {
	none := []permissions.ApprovalFact{}
	allowed := []permissions.ApprovalFact{{Decision: permissions.AllowOnce}}
	denied := []permissions.ApprovalFact{{Decision: permissions.Deny}}
	both := []permissions.ApprovalFact{{Decision: permissions.AllowAlways}, {Decision: permissions.AllowForTask}, {Decision: permissions.Deny}}
	const yes = "本次浏览有 1 项操作经人工批准。"
	const no = "本次浏览没有人工审批决定。"
	const mixed = "本次浏览有 2 项操作经人工批准，另有 1 项被拒绝。"
	for _, tc := range []struct {
		name  string
		facts []permissions.ApprovalFact
		text  string
		want  string
	}{
		{"only claim", allowed, "没有触发任何审批。", yes},
		{"automatic claim", allowed, "系统自动放行，审批没有触发。", yes},
		{"approval first", none, "人工已批准，网页可读。", "网页可读。\n" + no},
		{"spaced", allowed, "未 触发 审 批，网页可读。", "网页可读。\n" + yes},
		{"comma", allowed, "网页可读，未触发审批。标题已核实。", "网页可读。标题已核实。\n" + yes},
		{"parenthesis", allowed, "网页可读（未触发审批）。", "网页可读。\n" + yes},
		{"english", allowed, "No approval was required. The page was readable.", "The page was readable.\n" + yes},
		{"denied", denied, "你已经批准了。未能访问。", "未能访问。\n本次浏览有 1 项操作被人工拒绝。"},
		{"mixed", both, "核实了标题。", "核实了标题。\n" + mixed},
		{"repeated status", both, mixed + "\n[[approval_status]]", mixed},
		{"inline", allowed, "已打开。[[approval_status]]标题如下。", "已打开。" + yes + "标题如下。"},
		{"duplicate slots", allowed, "未触发审批。\n[[approval_status]]\n[[approval_status]]", yes},
		{"empty facts", none, "核实了标题。", "核实了标题。"},
		{"requested", none, "已打开。\n[[approval_status]]", "已打开。\n" + no},
		{"invented", none, "已经过审批。", no},
		{"no browser", nil, "任务已经过审批。", "本次任务没有提供人工审批记录。"},
		{"unrelated", nil, "FDA 已批准新药。", "FDA 已批准新药。"},
		{"technical", none, "来源 https://example.test/approval 返回 background_approval_unavailable。", "来源 https://example.test/approval 返回 background_approval_unavailable。"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := approvalText(tc.text, tc.facts, 0); got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestApprovalTextReservesSummaryBytes(t *testing.T) {
	const limit = browserreportdata.MaxSummaryBytes
	const status = "本次浏览有 1 项操作经人工批准。"
	for _, slot := range []string{"", approvalSlot} {
		n := limit - len(slot)
		text := slot + strings.Repeat("页", n/3) + strings.Repeat("a", n%3)
		got := approvalText(text, []permissions.ApprovalFact{{Decision: permissions.AllowAllWebForTask}}, limit)
		if len(got) > limit || len(got) < limit-4 || !utf8.ValidString(got) || strings.Contains(got, "�") || strings.Count(got, status) != 1 || strings.Contains(got, approvalSlot) {
			t.Fatalf("invalid summary of %d bytes, slot %q", len(got), slot)
		}
	}
}
