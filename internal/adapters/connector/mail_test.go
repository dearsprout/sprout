package connector

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/dearsprout/sprout/internal/adapters/connector/internal/auth"
	cc "github.com/dearsprout/sprout/internal/capabilities/connector"
)

func TestMailConsentBindsEnvelopeAndBody(t *testing.T) {
	c := testServices(t, nil)
	p := c.provider("mail")
	if e := p.File.Save(auth.Credential{Variant: "qq", Address: "me@qq.com", Secret: "only-test", Revision: "test"}); e != nil {
		t.Fatal(e)
	}
	body := strings.Repeat("内容", 200) + "\n最后一行"
	draft := cc.MailDraft{To: []string{"a@example.org", "b@example.org"}, Subject: "约时间", Body: body}
	encode := func(d cc.MailDraft) cc.Invocation {
		raw, _ := json.Marshal(map[string]any{"subject": d.Subject, "to": d.To, "body": d.Body})
		return cc.Invocation{Command: "send", Arguments: raw, Foreground: true}
	}
	in := encode(draft)
	plan, e := c.PrepareInvocation(t.Context(), "mail", in)
	if e != nil || plan.Method != "mail.send" || plan.Mode != "ask" || !strings.Contains(plan.Summary, body) || !strings.Contains(plan.Summary, draft.Subject) || !strings.Contains(plan.Summary, draft.To[1]) {
		t.Fatal("incomplete approval", e)
	}
	for _, field := range []string{"body", "to", "subject"} {
		modified := draft
		switch field {
		case "body":
			modified.Body += "!"
		case "to":
			modified.To = []string{"c@example.org"}
		case "subject":
			modified.Subject += "?"
		}
		if _, e := c.InvokeApproved(t.Context(), "mail", encode(modified), plan.Digest); !errors.Is(e, cc.ErrPermissionDenied) {
			t.Fatal(field, e)
		}
	}
	in.Foreground = false
	if _, e := c.PrepareInvocation(t.Context(), "mail", in); !errors.Is(e, cc.ErrPermissionDenied) {
		t.Fatal(e)
	}
	if plan, e := c.PrepareInvocation(t.Context(), "mail", cc.Invocation{Command: "list"}); e != nil || !plan.BackgroundRead || plan.Mode != "allow" {
		t.Fatal(e)
	}
	for _, bad := range []cc.MailDraft{
		{To: draft.To, Subject: "hi\r\nBcc: test@example.org", Body: "ok"},
		{To: []string{"a@b.org\nBcc: test@example.org"}, Subject: "hi", Body: "ok"},
		{To: make([]string, 51), Subject: "hello", Body: "ok"},
		{To: draft.To, Subject: "hello", Body: strings.Repeat("a", 16385)},
	} {
		if e := encode(bad).ValidateBuiltin("mail.send"); !errors.Is(e, cc.ErrInvalidInvocation) {
			t.Fatal("accepted invalid draft")
		}
	}
	if _, e := c.SetCredential(t.Context(), "mail", cc.CredentialInput{Variant: "example.com", Fields: map[string]string{"email": "a@example.com", "code": "invalid"}}); !errors.Is(e, cc.ErrCredentialRejected) {
		t.Fatal("unknown mailbox accepted")
	}
}
