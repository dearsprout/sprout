package activity

import (
	"encoding/json"
	"strings"
	"testing"

	data "github.com/dearsprout/sprout/internal/features/activity/contract"
)

func TestApprovalFactsAndOutput(t *testing.T) {
	in := ApprovalFacts(data.ApprovalInput{Category: "websites", Origin: "https://docs.example.com:8443", Summary: "curl --user user:pass -H 'Authorization: Bearer not-public' --api-key hidden", Task: "整理 token=private", Request: "帮我检查 " + strings.Repeat("甲", 1250) + "尾"})
	if in.Host != "docs.example.com" || strings.Contains(in.Request, "尾") || !strings.HasPrefix(in.Request, "帮我检查 ") || strings.Contains(in.Task, "private") || strings.Contains(in.Summary, "pass") || strings.Contains(in.Summary, "not-public") || strings.Contains(in.Summary, "hidden") {
		t.Fatal(in)
	}
	job := data.Observation{Kind: data.ApprovalSummary, Approval: in}
	for _, title := range []string{"访问网站", "访问 abc.docs.example.com", "打开docs.example.com.evil", "查看docs.example.com"} {
		out, err := Decode(job, `{"title":"`+title+`","explanation":"查找文件。"}`)
		if err != nil || (out.Title != "") != (title == "查看docs.example.com") || out.Explanation != "查找文件。" {
			t.Fatal(title, out, err)
		}
	}
	for _, bad := range []string{"", "  ", "\n标题", "行\r尾", "行\u2028尾", "secret=private", strings.Repeat("长", 65)} {
		for _, field := range []string{"title", "explanation"} {
			args := map[string]string{"title": "访问docs.example.com", "explanation": "查找文件。"}
			args[field] = bad
			raw, _ := json.Marshal(args)
			if out, err := Decode(job, string(raw)); err == nil || out != nil {
				t.Fatal(string(raw))
			}
		}
	}
	for _, bad := range []string{`{"title":"标题","explanation":"说明","decision":"allow_once"}`, `{"title":"标题","explanation":"说明"}{}`, `{"title":"标题"}`, `{"title":"标题","explanation":"` + strings.Repeat("长", 41) + `"}`} {
		if out, err := Decode(job, bad); err == nil || out != nil {
			t.Fatal(bad)
		}
	}
}
