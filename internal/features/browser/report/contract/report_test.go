package contract

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestReportStatusAndReasonContract(t *testing.T) {
	for _, input := range []map[string]string{
		{"status": Completed},
		{"status": NeedsInput, "reason": "sign_in"},
		{"status": NeedsInput, "reason": "verification"},
		{"status": NeedsInput, "reason": "captcha"},
		{"status": NeedsInput, "reason": "decision"},
		{"status": Blocked},
		{"status": Blocked, "reason": "sign_in"},
		{"status": Blocked, "reason": "approval_denied"},
		{"status": Blocked, "reason": "site_error"},
		{"status": Blocked, "reason": "browser_error"},
	} {
		input["summary"] = "  已核对页面\n仍缺用户确认。  "
		raw, _ := json.Marshal(input)
		report, err := Parse(string(raw))
		if err != nil || report.Status != input["status"] || report.Reason != input["reason"] {
			t.Fatalf("report %s: %+v err=%v", raw, report, err)
		}
		if report.Summary != "已核对页面\n仍缺用户确认。" {
			t.Fatalf("summary not trimmed: %q", report.Summary)
		}
	}
	// These are distinct original semantics, not a generic string enum.
	for _, raw := range []string{
		`{"status":"needs_input","reason":"site_error","summary":"不可访问"}`,
		`{"status":"blocked","reason":"verification","summary":"等待验证码"}`,
		`{"status":"completed","reason":"","summary":"已核对"}`,
	} {
		if _, err := Parse(raw); err == nil {
			t.Fatalf("inconsistent reason accepted: %s", raw)
		}
	}
}

func TestReportRejectsUnsupportedEvidenceAndMalformedInput(t *testing.T) {
	for _, raw := range []string{
		`null`, `[]`, `{}`, `{"status":"completed"}`, `{"summary":"ok"}`,
		`{"status":null,"summary":"ok"}`, `{"status":"completed","summary":null}`,
		`{"status":"blocked","summary":"ok","reason":null}`,
		`{"status":"done","summary":"ok"}`, `{"status":"completed","summary":"  "}`,
		`{"status":"completed","summary":"ok\u0000no"}`,
		`{"status":"completed","summary":"ok","products":[{}]}`,
		`{"status":"completed","summary":"ok","artifacts":["../fake_receipt"]}`,
		`{"status":"completed","summary":"ok","path":"/private/file"}`,
		`{"status":"completed","status":"blocked","summary":"ok"}`,
		`{"status":"completed","summary":"ok","unknown":true}`,
		`{"status":"completed","summary":"ok"} {}`,
		`{"status":"completed","summary":"ok"} trailing`,
		"{\"status\":\"completed\",\"summary\":\"\xff\"}",
	} {
		if _, err := Parse(raw); err == nil {
			t.Fatalf("invalid report accepted: %q", raw)
		}
	}
}

func TestReportSummaryPolicyBoundary(t *testing.T) {
	for _, size := range []int{MaxSummaryBytes, MaxSummaryBytes + 1} {
		raw, _ := json.Marshal(Report{Status: Completed, Summary: strings.Repeat("a", size)})
		_, err := Parse(string(raw))
		if (err == nil) != (size == MaxSummaryBytes) {
			t.Fatalf("size %d err=%v", size, err)
		}
	}
	report, err := Parse(`{"status":"completed","summary":"verified"}`)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(report)
	if strings.Contains(string(raw), "reason") {
		t.Fatalf("completed report acquired reason: %s", raw)
	}
}
