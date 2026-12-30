package tools

import (
	"encoding/json"
	"strings"
	"testing"

	p "github.com/dearsprout/sprout/internal/security/review/permission"
)

func TestApprovalPresentation(t *testing.T) {
	out := cards([]p.Approval{
		{Category: p.Exec, Summary: "cat private/token", Title: "查看目录", Explanation: "列出文件。"},
		{Category: p.Connectors, Title: "token abc", Explanation: "账户 12345678"},
		{Category: p.Websites, Title: "https://user:password@example.org/", Explanation: "private/data"},
	})
	raw, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"token", "12345678", "private/", "password", "example.org"} {
		if strings.Contains(string(raw), secret) {
			t.Fatal("sensitive data in approval history")
		}
	}
	if out[0]["title"] != "查看目录" || out[0]["explanation"] != "列出文件。" {
		t.Fatal("missing presentation", out[0])
	}
}
