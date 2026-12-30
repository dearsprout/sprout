package mail

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/textproto"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/connector/internal/auth"
	cc "github.com/dearsprout/sprout/internal/capabilities/connector"
	mb "github.com/dearsprout/sprout/internal/features/mailbox/contract"
	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
	msgtext "github.com/emersion/go-message/textproto"
)

// Use the connector's credential codec but never register the assistant as
// a connector account. A new key is staged before committing the DB pointer.
type AssistantMail struct {
	dir       string
	transport Transport
	agentMail *http.Client
}

func NewAssistantMail(home string, dial Dial) *AssistantMail {
	return &AssistantMail{dir: filepath.Join(home, "private", "assistant-mailbox"), transport: Network{dial}, agentMail: agentMailClient(dial)}
}
func (d *AssistantMail) Providers() []mb.MailboxProvider {
	out := []mb.MailboxProvider{{ID: mb.AgentMail, Name: "AgentMail", Signup: true, Help: "填写邮箱名和本人邮箱，用收到的 6 位验证码开通。解绑后，AgentMail 仍保留邮箱。"}}
	for _, m := range mailboxes {
		out = append(out, mb.MailboxProvider{ID: m.id, Name: m.name, Help: m.step, HelpURL: m.help})
	}
	return append(out, mb.MailboxProvider{ID: "custom", Name: "其他邮箱", Custom: true, Help: "填写收发服务器的主机名、端口和加密方式，使用邮箱服务商提供的授权码。"})
}
func (d *AssistantMail) file(key string) auth.File {
	return auth.File(filepath.Join(d.dir, key+".json"))
}
func (d *AssistantMail) checkDirectory() error {
	info, err := os.Lstat(d.dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil || !info.IsDir() {
		return cc.ErrUnavailable
	}
	return nil
}
func (d *AssistantMail) ForgetExcept(key string) error {
	if err := d.checkDirectory(); err != nil {
		return err
	}
	entries, err := os.ReadDir(d.dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return cc.ErrUnavailable
	}
	for _, e := range entries {
		name, jsonFile := strings.CutSuffix(e.Name(), ".json")
		owned := jsonFile && validMailboxKey.MatchString(name) || strings.HasPrefix(e.Name(), ".credential-")
		if owned && e.Name() != key+".json" && !e.IsDir() {
			if err = os.Remove(filepath.Join(d.dir, e.Name())); err != nil && !errors.Is(err, os.ErrNotExist) {
				return cc.ErrUnavailable
			}
		}
	}
	return nil
}
func accountMailbox(a mb.Account) (Mailbox, error) {
	if a.Provider == mb.AgentMail {
		if a.IMAP != nil || a.SMTP != nil || !cc.MailAddress(a.Address).Valid() || !strings.HasSuffix(a.Address, "@agentmail.to") {
			return Mailbox{}, mb.ErrConfig
		}
		return Mailbox{id: mb.AgentMail, imap: "imap.agentmail.to", smtp: "smtp.agentmail.to"}, nil
	}
	if a.Provider != "custom" {
		return mailboxFor(auth.Credential{Variant: a.Provider, Address: a.Address})
	}
	if a.IMAP == nil || a.SMTP == nil {
		return Mailbox{}, mb.ErrConfig
	}
	return Mailbox{id: "custom", imap: a.IMAP.Host, smtp: a.SMTP.Host, imapPort: strconv.Itoa(a.IMAP.Port), smtpPort: strconv.Itoa(a.SMTP.Port), imapUpgrade: a.IMAP.Encryption == "starttls", startTLS: a.SMTP.Encryption == "starttls"}, nil
}
func (d *AssistantMail) credentials(a mb.Account) (Mailbox, auth.Credential, error) {
	m, err := accountMailbox(a)
	if err != nil || !validMailboxKey.MatchString(a.Key) {
		return m, auth.Credential{}, mb.ErrConfig
	}
	if err := d.checkDirectory(); err != nil {
		return m, auth.Credential{}, mb.ErrLogin
	}
	v, err := d.file(a.Key).Load()
	if err != nil || v.Address != a.Address || v.Variant != a.Provider || v.Revision != a.Key {
		return m, auth.Credential{}, mb.ErrLogin
	}
	return m, v, nil
}

var validMailboxKey = regexp.MustCompile("^[0-9a-f]{32}$")

func mailConnectionError(err error) error {
	if errors.Is(err, cc.ErrCredentialRejected) {
		return mb.ErrLogin
	}
	return mb.ErrNetwork
}
func (d *AssistantMail) Verify(ctx context.Context, a mb.Account, code string) (mb.Cursor, error) {
	m, err := accountMailbox(a)
	if err != nil || !validMailboxKey.MatchString(a.Key) || a.Provider == mb.AgentMail {
		return mb.Cursor{}, mb.ErrConfig
	}
	if err := d.checkDirectory(); err != nil {
		return mb.Cursor{}, err
	}
	if a.Provider != "custom" {
		code = strings.ReplaceAll(code, " ", "")
	}
	v := auth.Credential{Variant: a.Provider, Address: a.Address, Secret: code, Revision: a.Key}
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	b, err := d.open(ctx, m, v)
	if err != nil {
		return mb.Cursor{}, err
	}
	cursor, err := b.Select()
	b.Close()
	if err != nil {
		return mb.Cursor{}, err
	}
	if err := d.checkSMTP(ctx, m, v); err != nil {
		return mb.Cursor{}, err
	}
	return cursor, d.file(a.Key).Save(v)
}
func (d *AssistantMail) checkSMTP(ctx context.Context, m Mailbox, v auth.Credential) error {
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	smtp, err := d.transport.Outgoing(ctx, m, v)
	if err != nil {
		return mailConnectionError(err)
	}
	smtp.Close()
	return nil
}
func (d *AssistantMail) Open(ctx context.Context, a mb.Account) (mb.Inbox, error) {
	if a.State == mb.PendingVerification {
		return nil, mb.ErrStale
	}
	m, v, err := d.credentials(a)
	if err != nil {
		return nil, err
	}
	if a.Provider == mb.AgentMail && a.LastSyncedAt == nil {
		if err := d.checkSMTP(ctx, m, v); err != nil {
			return nil, err
		}
	}
	b, err := d.open(ctx, m, v)
	if err != nil {
		return nil, err
	}
	if a.Provider == mb.AgentMail {
		b.authenticate = func(in *mb.Incoming, plain bool) {
			if slices.Contains(a.OwnerAddresses, in.From) {
				d.authenticateAgentMail(ctx, v, in, plain)
			}
		}
	}
	return b, nil
}
func (d *AssistantMail) open(ctx context.Context, m Mailbox, v auth.Credential) (*assistantInbox, error) {
	// Bound handshake and login independently of the long-lived IDLE socket.
	ctx, cancel := context.WithCancel(ctx)
	timer := time.AfterFunc(Timeout, cancel)
	defer timer.Stop()
	m.changed = make(chan struct{}, 1)
	c, err := d.transport.OpenInbox(ctx, m, v)
	if err != nil {
		cancel()
		return nil, mailConnectionError(err)
	}
	caps, err := c.Capability().Wait()
	if err != nil {
		cancel()
		c.Close()
		return nil, mb.ErrNetwork
	}
	return &assistantInbox{cancel: cancel, client: c, secret: v.Secret, idle: caps.Has(imap.CapIdle), changed: m.changed}, nil
}

type assistantInbox struct {
	cancel       context.CancelFunc
	client       *imapclient.Client
	secret       string
	idle         bool
	changed      chan struct{}
	authenticate func(*mb.Incoming, bool)
}

func (b *assistantInbox) Close() { b.cancel(); b.client.Close() }
func (b *assistantInbox) Delivery() string {
	if b.idle {
		return "idle"
	}
	return "poll"
}
func (b *assistantInbox) Select() (mb.Cursor, error) {
	defer time.AfterFunc(Timeout, b.cancel).Stop()
	select {
	case <-b.changed:
	default:
	}
	data, err := b.client.Select("INBOX", &imap.SelectOptions{ReadOnly: true}).Wait()
	if err != nil || data.UIDValidity == 0 || data.UIDNext == 0 {
		return mb.Cursor{}, mb.ErrNetwork
	}
	return mb.Cursor{Validity: data.UIDValidity, Next: uint32(data.UIDNext)}, nil
}
func (b *assistantInbox) UIDs(first, last uint32) ([]uint32, error) {
	defer time.AfterFunc(Timeout, b.cancel).Stop()
	var set imap.UIDSet
	set.AddRange(imap.UID(first), imap.UID(last))
	ids, err := searchUIDs(b.client, imap.SearchCriteria{UID: []imap.UIDSet{set}})
	if err != nil {
		return nil, mb.ErrNetwork
	}
	slices.Reverse(ids)
	var out []uint32
	for _, id := range ids {
		if first <= uint32(id) && uint32(id) <= last {
			out = append(out, uint32(id))
		}
	}
	return out, nil
}
func (b *assistantInbox) Wait(ctx context.Context) error {
	if !b.idle {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-b.client.Closed():
			return mb.ErrNetwork
		case <-time.After(time.Minute):
			return nil
		}
	}
	timer := time.AfterFunc(Timeout, b.cancel)
	cmd, err := b.client.Idle()
	timer.Stop()
	if err != nil {
		return mb.ErrNetwork
	}
	select {
	case <-ctx.Done():
		b.Close()
	case <-b.client.Closed():
	case <-b.changed:
	case <-time.After(25 * time.Minute):
	}
	defer time.AfterFunc(Timeout, b.cancel).Stop()
	if cmd.Close() != nil || cmd.Wait() != nil {
		return mb.ErrNetwork
	}
	return ctx.Err()
}

var messageIDs = regexp.MustCompile(`<([^<>\s@]+@[^<>\s@]+)>`)

func mailIDs(s string) []string {
	var ids []string
	for _, v := range messageIDs.FindAllStringSubmatch(s, -1) {
		if len(v[1]) <= 512 {
			ids = append(ids, v[1])
		}
	}
	return ids
}

// Keep the first result in wire order, never search below a failed or
// untrusted result for a more favourable one. Preserve the receiving hop.
func traceResult(raw []byte) (string, string) {
	h, err := msgtext.ReadHeader(bufio.NewReader(bytes.NewReader(raw)))
	if err != nil {
		return "", ""
	}
	fields := h.Fields()
	var received string
	for fields.Next() {
		switch strings.ToLower(fields.Key()) {
		case "received":
			// A local delivery hop ("by ...") may precede the inbound MX.
			// Crossing another Received field enters untrusted sender headers.
			if received != "" {
				return "", ""
			}
			v := strings.TrimSpace(fields.Value())
			if !strings.HasPrefix(strings.ToLower(v), "by ") {
				received = v
			}
		case "authentication-results":
			return received, fields.Value()
		case "from", "subject", "date", "message-id", "dkim-signature":
			return "", ""
		}
	}
	return "", ""
}
func automatic(h textproto.MIMEHeader) bool {
	for k, values := range h {
		k = strings.ToLower(k)
		if strings.HasPrefix(k, "list-") {
			return true
		}
		for _, v := range values {
			v = strings.TrimSpace(strings.ToLower(v))
			switch k {
			case "auto-submitted":
				if strings.TrimSpace(strings.SplitN(v, ";", 2)[0]) != "no" {
					return true
				}
			case "precedence", "x-autoreply", "x-autorespond", "x-auto-response-suppress", "x-failed-recipients":
				return true
			case "return-path":
				if v == "<>" {
					return true
				}
			case "content-type":
				if strings.HasPrefix(v, "multipart/report") || strings.Contains(v, "delivery-status") {
					return true
				}
			}
		}
	}
	return false
}

// MailboxTextSafe applies the same local credential check to chat excerpts,
// including sent replies, without opening an account or reading a credential.
func MailboxTextSafe(address, subject, body string) bool {
	_, err := safeMail([]string{address, subject + " " + body}, "")
	return err == nil
}

func (b *assistantInbox) Read(uid uint32) (mb.Incoming, error) {
	defer time.AfterFunc(Timeout, b.cancel).Stop()
	f := mailFetch{command: "mailbox", budget: MaxSize}
	m, err := f.fetch(b.client, imap.UID(uid), b.secret)
	in := mb.Incoming{UID: uid, MailboxMessage: mb.MailboxMessage{ReceivedAt: time.Now().UTC(), Attachments: []mb.MailboxAttachment{}}}
	if err != nil {
		select {
		case <-b.client.Closed():
			return in, mb.ErrNetwork
		default:
		}
		if errors.Is(err, cc.ErrProviderUnreachable) {
			return in, mb.ErrNetwork
		}
		in.Reason = mb.WithheldUnreadable
		return in, nil
	}
	if !f.received.IsZero() {
		in.ReceivedAt = f.received.UTC()
	}
	in.Subject, in.Body, in.Outer = m.Subject, m.Body, f.outer
	if addresses, e := m.addresses("From"); e == nil && len(addresses) == 1 && len(m.header["From"]) == 1 && cc.MailAddress(addresses[0]).Valid() {
		in.From = strings.ToLower(addresses[0])
	}
	in.Auto = automatic(textproto.MIMEHeader(m.header))
	if b.authenticate == nil {
		in.ReceivedHop, in.AuthResults = traceResult(f.rawHeader)
	}
	ids := mailIDs(m.header.Get("Message-ID"))
	if len(ids) == 1 && len(m.header["Message-Id"]) == 1 {
		in.MessageID = ids[0]
	}
	in.References = append(mailIDs(m.header.Get("References")), mailIDs(m.header.Get("In-Reply-To"))...)
	if n := len(in.References); n > 32 {
		in.References = append(in.References[:1], in.References[n-31:]...)
	}
	for _, a := range m.Files {
		in.Attachments = append(in.Attachments, mb.MailboxAttachment{Name: a.Name, Type: a.Type, Size: a.Size, SizeApproximate: a.SizeApproximate})
	}
	if _, err := safeMail([]any{in.MailboxMessage, in.References}, b.secret); err != nil {
		return mb.Incoming{UID: uid, MailboxMessage: mb.MailboxMessage{ReceivedAt: in.ReceivedAt, Attachments: []mb.MailboxAttachment{}, Reason: mb.WithheldSensitive}}, nil
	}
	if b.authenticate != nil && in.MessageID != "" && strings.TrimSpace(m.header.Get("Message-ID")) == "<"+in.MessageID+">" {
		b.authenticate(&in, f.firstPlain)
	}
	return in, nil
}
func (d *AssistantMail) Send(ctx context.Context, a mb.Account, r mb.Reply) error {
	m, v, err := d.credentials(a)
	if err != nil {
		return err
	}
	if r.From != a.Address || !slices.Contains(a.OwnerAddresses, r.To) || r.InReplyTo == "" || len(r.Body) > 16<<10 || strings.TrimSpace(r.Body) == "" {
		return mb.ErrStale
	}
	name, err := mb.NormalizeSenderName(a.SenderName)
	if err != nil {
		return err
	}
	plan := &outgoingMail{From: a.Address, FromName: name, To: []string{r.To}, Subject: r.Subject, Body: r.Body, InReplyTo: []string{r.InReplyTo}, References: append(slices.Clone(r.References), r.InReplyTo)}
	if plan.validate(true) != nil {
		return mb.ErrConfig
	}
	if _, err = safeMail(plan, v.Secret); err != nil {
		return mb.ErrConfig
	}
	domain := defaultMessageIDDomain
	if a.Provider == mb.AgentMail {
		domain = "agentmail.to"
	}
	wire, err := plan.wireForDomain(false, domain)
	if err != nil {
		return mb.ErrConfig
	}
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	smtp, err := d.transport.Outgoing(ctx, m, v)
	if err != nil {
		return mailConnectionError(err)
	}
	defer smtp.Close()
	if err = sendMail(smtp, wire); errors.Is(err, cc.ErrInvocationUnknown) {
		return mb.ErrUnknown
	}
	if err != nil {
		return mb.ErrNetwork
	}
	return nil
}
