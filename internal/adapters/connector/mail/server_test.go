package mail

import (
	"context"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dearsprout/sprout/internal/adapters/connector/internal/auth"
	"github.com/dearsprout/sprout/internal/adapters/connector/mail/testdata/mailserver"
	"github.com/emersion/go-imap/v2/imapclient"
	"github.com/emersion/go-smtp"
)

type mailFixture struct {
	*mailserver.Server
	v    auth.Credential
	home string
	file auth.File
}

func newMailFixture(t *testing.T) *mailFixture {
	t.Helper()
	f := &mailFixture{Server: mailserver.New(t, MaxSize), home: t.TempDir(), v: auth.Credential{Variant: "qq", Address: "me@qq.com", Secret: "fixture-only-test-secret", Revision: "one"}}
	f.file = auth.File(filepath.Join(f.home, "private", "mail.json"))
	if err := f.file.Save(f.v); err != nil {
		t.Fatal(err)
	}
	return f
}
func (f *mailFixture) OpenInbox(_ context.Context, m Mailbox, v auth.Credential) (*imapclient.Client, error) {
	return LoginInbox(f.InboxConn(), m, v)
}

func (f *mailFixture) Outgoing(_ context.Context, _ Mailbox, v auth.Credential) (*smtp.Client, error) {
	c := smtp.NewClient(f.SMTPConn())
	if f.SMTPAuth {
		return LoginOutgoing(c, v)
	}
	return c, nil
}

type serviceRoundTrip func(*http.Request) (*http.Response, error)

func (fn serviceRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return fn(r) }

func testResponse(status int, body string) (*http.Response, error) {
	return &http.Response{Header: make(http.Header), StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}, nil
}
