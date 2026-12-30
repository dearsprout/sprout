package connector

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/dearsprout/sprout/internal/adapters/connector/internal/auth"
	"github.com/dearsprout/sprout/internal/adapters/connector/mail"
	"github.com/dearsprout/sprout/internal/adapters/connector/mail/testdata/mailserver"
	cc "github.com/dearsprout/sprout/internal/capabilities/connector"
	"github.com/emersion/go-imap/v2/imapclient"
	"github.com/emersion/go-smtp"
)

// Only the protocol endpoints are replaced. Calls still pass through the
// catalog, permission/credential revisions, IMAP parser and SMTP encoder.
type mailFixture struct {
	*mailserver.Server
	t       *testing.T
	v       auth.Credential
	catalog *Catalog
}

func newMailFixture(t *testing.T) *mailFixture {
	t.Helper()
	f := &mailFixture{Server: mailserver.New(t, mail.MaxSize), t: t, catalog: testServices(t, nil), v: auth.Credential{Variant: "qq", Address: "me@qq.com", Secret: "fixture-only-test-secret", Revision: "one"}}
	p := f.catalog.provider("mail")
	p.mail.Transport = f
	if err := p.File.Save(f.v); err != nil {
		t.Fatal(err)
	}
	return f
}
func (f *mailFixture) OpenInbox(_ context.Context, m mail.Mailbox, v auth.Credential) (*imapclient.Client, error) {
	return mail.LoginInbox(f.InboxConn(), m, v)
}

func (f *mailFixture) Outgoing(_ context.Context, _ mail.Mailbox, v auth.Credential) (*smtp.Client, error) {
	c := smtp.NewClient(f.SMTPConn())
	if f.SMTPAuth {
		return mail.LoginOutgoing(c, v)
	}
	return c, nil
}
func (f *mailFixture) id(folder string) string { return mail.MessageID(f.v, folder, 93, 7) }
func (f *mailFixture) invoke(cmd string, args map[string]any) (string, error) {
	f.t.Helper()
	b, _ := json.Marshal(args)
	return testInvoke(f.t, f.catalog, "mail", cmd, string(b))
}
func (f *mailFixture) must(cmd string, args map[string]any) string {
	f.t.Helper()
	out, e := f.invoke(cmd, args)
	if e != nil {
		f.t.Fatalf("%s: %v, trace %s", cmd, e, f.Trace())
	}
	return out
}
func mailCall(cmd string, args map[string]any) cc.Invocation {
	data, _ := json.Marshal(args)
	return cc.Invocation{Foreground: true, Command: cmd, Arguments: data}
}
