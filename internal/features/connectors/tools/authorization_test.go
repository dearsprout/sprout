package tools

import (
	"encoding/json"
	"strings"
	"testing"

	cc "github.com/dearsprout/sprout/internal/capabilities/connector"
	p "github.com/dearsprout/sprout/internal/security/review/permission"
)

func TestUserAuthorizationConnectorDescription(t *testing.T) {
	for _, tc := range []struct {
		method, command, mode string
		write, screen         bool
	}{
		{"mail.send", "reply", "allow", true, false}, {"calendar.manage", "delete_event", "ask", true, false},
		{"reminders.manage", "update", "ask", true, false}, {"mail.read", "search", "ask", false, false},
		{"music.write", "like", "allow", false, false}, {"calendar.create", "create_event", "allow", false, false},
		{"social.write", "publish_post", "allow", true, false},
		{"files.write", "upload", "ask", true, false}, {"billing.pay", "pay_invoice", "allow", false, true},
		{"settings", "change_password", "ask", false, true}, {"account.update", "rename", "allow", false, true},
	} {
		args := map[string]any{"to": []string{"miao@example.org"}, "span": "future", "start": "16:00", "event_id": "ev22", "body": "Bearer SHOULD_NOT_SHOW " + strings.Repeat("句", 700), "credentials": map[string]string{"secret": "SHOULD_NOT_SHOW"}, "details": []any{map[string]string{"apiKey": "SHOULD_NOT_SHOW"}}}
		raw, _ := json.Marshal(args)
		a := p.Action{Origin: "fixture"}
		describeInvocation(&a, cc.InvocationPlan{Method: tc.method, Mode: tc.mode, Account: "bound", Summary: "SHOULD_NOT_SHOW"}, cc.Invocation{Command: tc.command, Arguments: raw})
		if a.ScreenOnly != tc.screen || a.ExternalWrite != tc.write || strings.Contains(a.Operation, "SHOULD_NOT_SHOW") {
			t.Fatal(tc, a.ExternalWrite, a.ScreenOnly)
		}
		if tc.screen {
			if a.Operation != "" {
				t.Fatal("sensitive input exposed")
			}
			continue
		}
		for _, v := range []string{tc.command, "bound", "miao@example.org", "16:00", "ev22", "future", "正文已截断"} {
			if !strings.Contains(a.Operation, v) {
				t.Fatal(tc, v)
			}
		}
	}
}

func TestResolvedMailReview(t *testing.T) {
	a := p.Action{Origin: "mail"}
	plan := cc.InvocationPlan{Method: "mail.send", Mode: "ask", Summary: "untrusted summary", ResolvedMail: json.RawMessage(`{"from":"me@example.org","to":["you@example.org"],"bcc":["hidden@example.org"],"body":"Bearer DO_NOT_SHOW","attachments":[{"name":"文件","size":3}]}`)}
	describeInvocation(&a, plan, cc.Invocation{Command: "send_draft", Arguments: json.RawMessage(`{"messageId":"opaque"}`)})
	if !a.ExternalWrite || strings.Contains(a.Operation, "DO_NOT_SHOW") || strings.Contains(a.Operation, "untrusted summary") {
		t.Fatal(a.Operation)
	}
	for _, value := range []string{"opaque", "me@example.org", "you@example.org", "hidden@example.org", "文件"} {
		if !strings.Contains(a.Operation, value) {
			t.Fatalf("missing %s", value)
		}
	}
}
