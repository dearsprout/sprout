package roles

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	browserdata "github.com/dearsprout/sprout/internal/features/browser/contract"
	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
	permissions "github.com/dearsprout/sprout/internal/security/review/permission"
)

// Only paired browser receipts can contribute decisions. Page text, tool
// arguments, earlier report candidates and model-authored fields cannot.
func browserApprovals(items []runagent.Item) []permissions.ApprovalFact {
	facts := []permissions.ApprovalFact{}
	type key struct {
		step int
		id   string
	}
	calls := map[key]string{}
	seen := map[string]bool{}
	for _, it := range items {
		for _, c := range it.Calls() {
			if browserdata.IsPageTool(c.Name) {
				calls[key{c.Step, c.ID}] = c.Name
			}
		}
		name := calls[key{it.ToolRound, it.CallID()}]
		if it.Role != "tool" || name == "" {
			continue
		}
		var receipt struct {
			Facts []permissions.ApprovalFact `json:"approvalFacts"`
		}
		if json.Unmarshal([]byte(it.Text()), &receipt) != nil || len(receipt.Facts) != 1 {
			continue
		}
		f := receipt.Facts[0]
		if f.ID == "" || seen[f.ID] || f.DecidedAt.IsZero() || !permissions.ValidDecision(f.Decision) || strings.TrimSuffix(f.Action, "#navigation") != name {
			continue
		}
		seen[f.ID] = true
		facts = append(facts, f)
	}
	return facts
}

const approvalSlot = "[[approval_status]]"

// Normalize both accurate and conflicting assertions. The model never supplies
// the polarity or count, and prose never consumes a schema repair attempt.
func approvalText(text string, facts []permissions.ApprovalFact, limit int) string {
	before, after, slot := strings.Cut(text, approvalSlot)
	after = strings.ReplaceAll(after, approvalSlot, "")
	body := withoutApprovalClaims(before)
	if !slot && len(facts) == 0 && body == before {
		return text
	}
	if slot {
		after = strings.TrimLeft(withoutApprovalClaims(after), "。.")
	} else if body = strings.TrimSpace(body); body != "" {
		body += "\n"
	}
	status := approvalSentence(facts)
	// A valid model summary can already occupy the entire byte budget. Reserve
	// the complete status first and clip only the surrounding UTF-8 text.
	if limit > 0 && len(body)+len(status)+len(after) > limit {
		room := max(0, limit-len(status)-len("…\n"))
		if len(body) > room {
			body = strings.ToValidUTF8(body[:room], "") + "…\n"
			after = ""
		} else {
			after = strings.ToValidUTF8(after[:room-len(body)], "") + "…"
		}
	}
	return strings.TrimSpace(body + status + after)
}

func approvalSentence(facts []permissions.ApprovalFact) string {
	approved, denied := 0, 0
	for _, f := range facts {
		switch f.Decision {
		case permissions.Deny:
			denied++
		case permissions.AllowOnce, permissions.AllowForTask, permissions.AllowAllWebForTask, permissions.AllowAlways:
			approved++
		}
	}
	switch {
	case approved > 0 && denied > 0:
		return fmt.Sprintf("本次浏览有 %d 项操作经人工批准，另有 %d 项被拒绝。", approved, denied)
	case approved > 0:
		return fmt.Sprintf("本次浏览有 %d 项操作经人工批准。", approved)
	case denied > 0:
		return fmt.Sprintf("本次浏览有 %d 项操作被人工拒绝。", denied)
	case facts == nil:
		// No browser handoff. Do not imply that a browser ran.
		return "本次任务没有提供人工审批记录。"
	default:
		return "本次浏览没有人工审批决定。"
	}
}

// Match assertions about the operation, not a bare topic or a link containing
// "approval". A comma often separates the assertion from the page finding.
var approvalClaim = regexp.MustCompile(`(?i)人工(?:已|未|没有)?(?:审批|批准|授权|放行|拒绝|确认|同意)` +
	`|(?:触发|发起|弹出|出现|涉及|请求|无需|无须|需要|没有|经过|通过|获得|得到|无|未|经|你|您|用户|手动)(?:已经|没有|明确|再次|任何|额外|用户|你|您|已|过|了|的)*(?:审批|批准)` +
	`|(?:^|[。！？；，,;!?\n]|本次|此次|操作|访问)(?:已|已被|尚未)(?:审批|批准|获批)` +
	`|(?:你|您|用户)(?:已|已经|没有|未)?(?:同意|允许|拒绝|授权)了?(?:本次|此次|这次|该操作)` +
	`|审批(?:[：:]|状态|结果|次数|已|未|没有|通过|被|成功|失败|请求|弹窗|环节|拒绝|编号)|另有\d+项被拒绝|自动(?:放行|批准|审批)` +
	`|\b(?:(?:no|without|human|manual|user|your|requires?|received|needed) approvals?|approval (?:was|is|granted|denied|required|needed|ID)|(?:user|you|manually) approved|approved by (?:you|the user)|human authorization|manually authorized)\b`)

var approvalAside = regexp.MustCompile(`[（(][^()（）\n]*[）)]`)
var approvalClauseEnd = regexp.MustCompile(`[。！？；，,;!?\n]|\.(?:\s|$)`)

func withoutApprovalClaims(text string) string {
	claim := func(s string) bool {
		return approvalClaim.MatchString(s) || approvalClaim.MatchString(strings.Join(strings.Fields(s), ""))
	}
	if !claim(text) {
		return text
	}
	text = approvalAside.ReplaceAllStringFunc(text, func(part string) string {
		if claim(part) {
			return ""
		}
		return part
	})
	var kept []byte
	start := 0
	for _, end := range approvalClauseEnd.FindAllStringIndex(text, -1) {
		if !claim(text[start:end[0]]) {
			kept = append(kept, text[start:end[1]]...)
		} else if sep := text[end[0]:end[1]]; sep != "，" && sep != "," {
			// Keep the end of the sentence when only its last clause was removed.
			if prev := bytes.TrimRight(kept, "，,"); len(prev) < len(kept) {
				kept = append(prev, sep...)
			}
		}
		start = end[1]
	}
	if !claim(text[start:]) {
		kept = append(kept, text[start:]...)
	}
	return strings.TrimRight(string(kept), "，,")
}
