package mail

import (
	"context"
	"errors"
	"net/mail"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/connector/mail/testdata/mailserver"
	mb "github.com/dearsprout/sprout/internal/features/mailbox/contract"
	"github.com/dearsprout/sprout/internal/shared/record"
)

func assistantFixture(t *testing.T) (*mailFixture, *AssistantMail, mb.Account) {
	f := newMailFixture(t)
	f.UIDNext = 8
	f.SMTPAuth = true
	f.Raw = "Received: from sender by newmx.qq.com with SMTP\r\nAuthentication-Results: mx.qq.com; dmarc=pass header.from=example.org\r\nAuthentication-Results: forged.example; dkim=pass header.d=other.example\r\n" + mailserver.Sample
	d := NewAssistantMail(f.home, nil)
	d.transport = f
	a := mb.Account{Key: record.NewID(), MailboxSettings: mb.MailboxSettings{Provider: "qq", Address: "assistant@qq.com", OwnerAddresses: []string{"first@example.org"}}}
	return f, d, a
}

func checkAssistantSender(t *testing.T, f *mailFixture, header mail.Header, name, address string) {
	t.Helper()
	from, err := header.AddressList("From")
	if err != nil || len(header["From"]) != 1 || len(from) != 1 || from[0].Name != name || from[0].Address != address || header.Get("Bcc") != "" {
		t.Fatalf("unexpected From %q: %v", header["From"], err)
	}
	if strings.IndexFunc(header.Get("From"), func(r rune) bool { return r > 127 }) >= 0 {
		t.Fatal("unencoded display name")
	}
	if !slices.Contains(strings.Split(f.Trace(), "\n"), "MAIL FROM:<"+address+">") {
		t.Fatal("SMTP envelope must contain only the address")
	}
}

func TestAssistantMailLoginIdleReadAndSend(t *testing.T) {
	f, d, a := assistantFixture(t)
	f.PostLoginCaps = "IDLE UIDPLUS"
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	c, err := d.Verify(ctx, a, "test-only-app-code")
	if err != nil || c.Validity != 93 || c.Next != 8 || !strings.Contains(f.Trace(), "AUTH") || strings.Contains(f.Trace(), "DATA") {
		t.Fatal(c, err, f.Trace())
	}
	b, err := d.Open(ctx, a)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if b.Delivery() != "idle" {
		t.Fatal(b.Delivery())
	}
	if _, err = b.Select(); err != nil {
		t.Fatal(err)
	}
	if err = b.Wait(ctx); err != nil {
		t.Fatal(err)
	}
	ids, err := b.UIDs(7, 7)
	if err != nil || len(ids) != 1 || ids[0] != 7 {
		t.Fatal(ids, err)
	}
	in, err := b.Read(7)
	if err != nil || in.From != "first@example.org" || in.MessageID != "last@example.org" || len(in.Attachments) != 1 || !strings.Contains(in.Outer, "春天") || !strings.HasPrefix(in.AuthResults, "mx.qq.com;") {
		t.Fatalf("%+v %v", in, err)
	}
	trace := f.Trace()
	for _, want := range []string{"CAPABILITY", "EXAMINE", "IDLE", "DONE", "BODY.PEEK[HEADER]", "BODY.PEEK[1]"} {
		if !strings.Contains(trace, want) {
			t.Error(want, trace)
		}
	}
	for _, forbidden := range []string{"BODY.PEEK[2]", "UID STORE", "SELECT ", "test-only-app-code"} {
		if strings.Contains(trace, forbidden) {
			t.Fatal("unexpected protocol operation")
		}
	}
	reply := mb.Reply{MailboxApproval: mb.MailboxApproval{From: a.Address, To: in.From, Subject: "Re: 合同", Body: "查过了", InReplyTo: in.MessageID}, References: in.References}
	a.SenderName = "Alice\r\nBcc: other@example.org"
	if !errors.Is(d.Send(ctx, a, reply), mb.ErrSenderName) || strings.Contains(f.Trace(), "MAIL FROM") {
		t.Fatal("unsafe display name reached SMTP")
	}
	a.SenderName = `Doe, "Alice" <Team> \`
	if err = d.Send(ctx, a, reply); err != nil {
		t.Fatal(err)
	}
	if len(f.Deliveries) != 1 || len(f.Rcpts) != 1 || !strings.Contains(f.Rcpts[0], in.From) || !strings.Contains(f.Deliveries[0], "In-Reply-To: <last@example.org>") || !strings.Contains(f.Deliveries[0], "<root@example.org>") {
		t.Fatal("reply envelope or threading")
	}
	sent, err := mail.ReadMessage(strings.NewReader(f.Deliveries[0]))
	if err != nil {
		t.Fatal(err)
	}
	checkAssistantSender(t, f, sent.Header, a.SenderName, a.Address)
	reply.To = "reply@example.org"
	if !errors.Is(d.Send(ctx, a, reply), mb.ErrStale) {
		t.Fatal("Reply-To escaped owner restriction")
	}
	if err = d.ForgetExcept(""); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(string(d.file(a.Key))); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("credential remained")
	}
	if v, err := f.file.Load(); err != nil || v.Address != f.v.Address {
		t.Fatal("connector account changed")
	}
}
func TestAssistantMailPollDisconnectAndAmbiguousData(t *testing.T) {
	for _, idle := range []bool{false, true} {
		f, d, a := assistantFixture(t)
		f.Caps = "IDLE"
		f.PostLoginCaps = "UIDPLUS"
		if idle {
			f.PostLoginCaps = "IDLE"
			f.DropIdle = true
		}
		f.DropData = true
		if _, err := d.Verify(t.Context(), a, "test-app-password"); err != nil {
			t.Fatal(err)
		}
		b, err := d.Open(t.Context(), a)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = b.Select(); err != nil {
			t.Fatal(err)
		}
		if idle {
			if err = b.Wait(t.Context()); !errors.Is(err, mb.ErrNetwork) {
				t.Fatal(err)
			}
		} else {
			if b.Delivery() != "poll" {
				t.Fatal("used pre-login capability")
			}
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Millisecond)
			err = b.Wait(ctx)
			cancel()
			if !errors.Is(err, context.DeadlineExceeded) || strings.Contains(f.Trace(), "IDLE") {
				t.Fatal(err)
			}
		}
		b.Close()
		err = d.Send(t.Context(), a, mb.Reply{MailboxApproval: mb.MailboxApproval{To: a.OwnerAddresses[0], From: a.Address, Body: "hello", InReplyTo: "x@example.org"}})
		if !errors.Is(err, mb.ErrUnknown) || len(f.Deliveries) != 1 {
			t.Fatal(err)
		}
	}
}
func TestAssistantMailSkipsAndWithholds(t *testing.T) {
	for _, header := range []string{"Precedence: bulk", "Auto-Submitted: auto-replied", "List-Unsubscribe: <mailto:x@example.org>", "Return-Path: <>", "Content-Type: multipart/report; report-type=delivery-status"} {
		f, d, a := assistantFixture(t)
		f.Raw = header + "\r\n" + mailserver.Sample
		if _, err := d.Verify(t.Context(), a, "test-app-password"); err != nil {
			t.Fatal(err)
		}
		b, err := d.Open(t.Context(), a)
		if err != nil {
			t.Fatal(err)
		}
		in, err := b.Read(7)
		b.Close()
		if err != nil || !in.Auto {
			t.Fatal(header, err)
		}
	}
	f, d, a := assistantFixture(t)
	f.Raw = strings.Replace(f.Raw, "春天的正文", "登录验证码 123456", 1)
	if _, err := d.Verify(t.Context(), a, "test-app-password"); err != nil {
		t.Fatal(err)
	}
	b, err := d.Open(t.Context(), a)
	if err != nil {
		t.Fatal(err)
	}
	in, err := b.Read(7)
	b.Close()
	if err != nil || in.Body != "" || in.Reason == "" {
		t.Fatal("sensitive message not withheld", err)
	}
}

func TestAssistantMailTraceBoundary(t *testing.T) {
	const hop = "Received: from sender by mx.google.com with SMTP\r\n"
	const fake = "Authentication-Results: mx.google.com; dmarc=pass header.from=example.org\r\n"
	const from = "From: me@example.org\r\n"
	for _, prefix := range []string{
		hop + "Authentication-Results: mx.google.com; dmarc=fail header.from=example.org\r\n",
		hop + "Authentication-Results: attacker.invalid; dmarc=pass header.from=example.org\r\n",
		hop + from, hop + hop, "Received: from someone by attacker.invalid\r\n" + hop,
	} {
		_, result := traceResult([]byte(prefix + fake + from + "\r\n"))
		if strings.HasPrefix(result, "mx.google.com; dmarc=pass") {
			t.Fatal("trusted injected result", prefix)
		}
	}
	received, result := traceResult([]byte("Received: by local-delivery\r\n" + hop + fake + from + "\r\n"))
	if !strings.HasPrefix(received, "from sender") || !strings.HasPrefix(result, "mx.google.com; dmarc=pass") {
		t.Fatal(received, result)
	}
	for _, tag := range []string{"blockquote", "div class=\"gmail_quote\""} {
		body, err := decodeMailText(strings.NewReader("<p>天气如何</p><"+tag+">转发内容<img src=\"https://example.org/pixel\">"), "text/html", "utf-8", "test-secret", false, true)
		if err != nil || !strings.Contains(body, "\n>") || strings.Contains(body, "pixel") {
			t.Fatal(err, body)
		}
	}
}
