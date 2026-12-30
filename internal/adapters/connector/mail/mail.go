// Package mail implements the connector and assistant mailbox protocols.
package mail

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net"
	"slices"
	"strings"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/connector/internal/auth"
	cc "github.com/dearsprout/sprout/internal/capabilities/connector"
	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
	"github.com/emersion/go-sasl"
	"github.com/emersion/go-smtp"
)

type Dial func(context.Context, string, string) (net.Conn, error)

// Client shares the catalog account across preparation, protocol calls and
// the final revision check before publishing an attachment.
type Client struct {
	*auth.Account
	Transport
	Files Files
}

type Command struct {
	Command, Method string
	Arguments       json.RawMessage
	Revision        string
	Plan            *Plan
}

type Mailbox struct {
	id, name, domain, imap, smtp, help, step string
	startTLS, sendID                         bool
	imapPort, smtpPort                       string
	imapUpgrade                              bool
	changed                                  chan struct{}
}

const neteaseHelp = "/faqDetail.do?code=d7a5dc8471cd0c0e8b4b8f4f8e49998b374173cfe9171305fa1ce630d7f67ac2a5feb28b66796d3b"
const neteaseStep = "进入网页版邮箱的「设置」→「POP3/SMTP/IMAP」，开启 IMAP 服务，按提示验证并取得客户端授权码。"

var mailboxes = []Mailbox{
	{id: "qq", name: "QQ 邮箱", domain: "qq.com", imap: "imap.qq.com", smtp: "smtp.qq.com", help: "https://service.mail.qq.com/detail/123/141", step: "在网页版 QQ 邮箱的设置中打开账户，启用 IMAP/SMTP 服务，按提示验证并生成授权码。"},
	{id: "163", name: "163 邮箱", domain: "163.com", imap: "imap.163.com", smtp: "smtp.163.com", help: "https://help.mail.163.com" + neteaseHelp, step: neteaseStep, sendID: true},
	{id: "126", name: "126 邮箱", domain: "126.com", imap: "imap.126.com", smtp: "smtp.126.com", help: "https://help.mail.126.com" + neteaseHelp, step: neteaseStep, sendID: true},
	{id: "icloud", name: "iCloud 邮箱", domain: "icloud.com", imap: "imap.mail.me.com", smtp: "smtp.mail.me.com", help: "https://support.apple.com/zh-cn/102654", step: "为 Apple 账户开启双重认证。在账户网站的「登录和安全」中选「App 专用密码」，为 Sprout 生成密码。", startTLS: true},
	{id: "gmail", name: "Gmail", domain: "gmail.com", imap: "imap.gmail.com", smtp: "smtp.gmail.com", help: "https://support.google.com/mail/answer/185833?hl=zh-Hans", step: "开启 Google 账号两步验证，在「应用专用密码」中为 Sprout 生成密码。如果账号没有这项功能，暂时无法连接。"},
}

func Variants() []cc.ConnectionVariant {
	var out []cc.ConnectionVariant
	for _, m := range mailboxes {
		label := "授权码"
		if m.id == "icloud" || m.id == "gmail" {
			label = "专用密码"
		}
		out = append(out, cc.ConnectionVariant{ID: m.id, Label: m.name, ConnectionForm: cc.ConnectionForm{
			HelpURL: m.help, HelpLabel: "查看" + m.name + "帮助", Steps: []string{m.step, "填写完整邮箱地址，粘贴刚取得的" + label + "。"},
			Fields: []cc.ConnectionField{{ID: "email", Kind: "email", Label: "邮箱地址", Placeholder: "name@" + m.domain}, {ID: "code", Kind: "secret", Label: label, Placeholder: "粘贴" + label}},
		}})
	}
	return out
}
func mailboxFor(v auth.Credential) (Mailbox, error) {
	for _, m := range mailboxes {
		if m.id == v.Variant && cc.MailAddress(v.Address).Valid() && strings.HasSuffix(strings.ToLower(v.Address), "@"+m.domain) {
			return m, nil
		}
	}
	return Mailbox{}, auth.Rejected("请检查邮箱地址是否完整，并选择对应的邮箱服务")
}

const (
	Timeout = 110 * time.Second
	MaxSize = 25 << 20
	// Allow for MIME base64 expansion and wrapping of a decoded 25 MiB file.
	maxMailWirePart = 36 << 20
)

type mailError struct {
	cause   error
	message string
}

func (e mailError) Error() string { return e.message }
func (e mailError) Unwrap() error { return e.cause }

func mailInvalid(reason string) error { return mailError{cc.ErrInvalidInvocation, reason} }

var ErrApprovalChanged = mailError{cc.ErrPermissionDenied, "邮件、附件、连接或权限已变化，请重新查询并确认后再操作"}
var ErrStale = mailInvalid("连接、文件夹或邮件标识已失效，请重新查询邮件")
var oversizedMail = mailInvalid("单封邮件含附件和编码最多 25 MiB，请缩小附件或在邮箱中处理")

func Failure(err error) error {
	if errors.Is(err, cc.ErrResponseWithheld) && !errors.Is(err, cc.ErrInvocationUnknown) {
		return mailError{err, "邮件可能含凭据、验证码或无法安全读取的内容，已扣留。请在邮箱中查看。"}
	}
	if errors.Is(err, cc.ErrInvocationUnknown) && !errors.Is(err, cc.ErrMailUnknown) {
		return errors.Join(err, cc.ErrMailOperationUnknown)
	}
	return err
}

type Transport interface {
	OpenInbox(context.Context, Mailbox, auth.Credential) (*imapclient.Client, error)
	Outgoing(context.Context, Mailbox, auth.Credential) (*smtp.Client, error)
}
type Network struct{ Dial Dial }

type boundedMailConn struct {
	net.Conn
	reader io.Reader
}

func (c *boundedMailConn) Read(b []byte) (int, error) { return c.reader.Read(b) }
func (p Network) mailConn(ctx context.Context, host, port string, upgrade bool) (net.Conn, error) {
	if p.Dial == nil {
		return nil, cc.ErrProviderUnreachable
	}
	c, e := p.Dial(ctx, "tcp", net.JoinHostPort(host, port))
	if e != nil {
		return nil, cc.ErrProviderUnreachable
	}
	context.AfterFunc(ctx, func() { _ = c.Close() })
	if deadline, ok := ctx.Deadline(); ok {
		_ = c.SetDeadline(deadline)
	}
	var stream net.Conn = c
	if !upgrade {
		t := tls.Client(c, mailTLS(host))
		if t.HandshakeContext(ctx) != nil {
			c.Close()
			return nil, cc.ErrProviderUnreachable
		}
		stream = t
	}
	return &boundedMailConn{stream, io.LimitReader(stream, maxMailWirePart+(4<<20))}, nil
}
func mailTLS(host string) *tls.Config {
	return &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12}
}

const mailAuthError = auth.Rejected("邮箱拒绝了登录。请检查邮箱地址、授权码或专用密码，并确认已开启收发服务")

func (p Network) OpenInbox(ctx context.Context, m Mailbox, v auth.Credential) (*imapclient.Client, error) {
	if m.imapPort == "" {
		m.imapPort = "993"
	}
	conn, err := p.mailConn(ctx, m.imap, m.imapPort, m.imapUpgrade)
	if err != nil {
		return nil, err
	}
	return LoginInbox(conn, m, v)
}
func LoginInbox(conn net.Conn, m Mailbox, v auth.Credential) (*imapclient.Client, error) {
	opts := &imapclient.Options{WordDecoder: &mime.WordDecoder{CharsetReader: displayCharset}}
	if m.changed != nil {
		opts.UnilateralDataHandler = &imapclient.UnilateralDataHandler{Mailbox: func(d *imapclient.UnilateralDataMailbox) {
			if d.NumMessages != nil {
				select {
				case m.changed <- struct{}{}:
				default:
				}
			}
		}}
	}
	var c *imapclient.Client
	if m.imapUpgrade {
		opts.TLSConfig = mailTLS(m.imap)
		var err error
		c, err = imapclient.NewStartTLS(conn, opts)
		if err != nil {
			conn.Close()
			return nil, cc.ErrProviderUnreachable
		}
	} else {
		c = imapclient.New(conn, opts)
	}
	if err := c.Login(v.Address, v.Secret).Wait(); err != nil {
		c.Close()
		var status *imap.Error
		if errors.As(err, &status) && status.Type == imap.StatusResponseTypeNo {
			return nil, mailAuthError
		}
		return nil, cc.ErrProviderUnreachable
	}
	if m.sendID {
		if _, err := c.ID(&imap.IDData{Name: "Sprout", Version: "1.0", Vendor: "Sprout"}).Wait(); err != nil {
			c.Close()
			return nil, cc.ErrProviderUnreachable
		}
	}
	return c, nil
}

func (p Network) Outgoing(ctx context.Context, m Mailbox, v auth.Credential) (*smtp.Client, error) {
	port := "465"
	if m.startTLS {
		port = "587"
	}
	if m.smtpPort != "" {
		port = m.smtpPort
	}
	conn, err := p.mailConn(ctx, m.smtp, port, m.startTLS)
	if err != nil {
		return nil, err
	}
	var c *smtp.Client
	if m.startTLS {
		c, err = smtp.NewClientStartTLS(conn, mailTLS(m.smtp))
		if err != nil {
			conn.Close()
			return nil, cc.ErrProviderUnreachable
		}
	} else {
		c = smtp.NewClient(conn)
	}
	return LoginOutgoing(c, v)
}
func LoginOutgoing(c *smtp.Client, v auth.Credential) (*smtp.Client, error) {
	_, methods := c.Extension("AUTH")
	auth := sasl.NewPlainClient("", v.Address, v.Secret)
	if !slices.Contains(strings.Fields(methods), "PLAIN") && slices.Contains(strings.Fields(methods), "LOGIN") {
		auth = sasl.NewLoginClient(v.Address, v.Secret)
	}
	if err := c.Auth(auth); err != nil {
		c.Close()
		var status *smtp.SMTPError
		if errors.As(err, &status) && status.Code == 535 {
			return nil, mailAuthError
		}
		return nil, cc.ErrProviderUnreachable
	}
	return c, nil
}

func (p *Client) Verify(ctx context.Context, v auth.Credential) error {
	m, err := mailboxFor(v)
	if err != nil {
		return err
	}
	c, err := p.OpenInbox(ctx, m, v)
	if err != nil {
		return err
	}
	_, err = c.Select("INBOX", &imap.SelectOptions{ReadOnly: true}).Wait()
	c.Close()
	if err != nil {
		return cc.ErrProviderUnreachable
	}
	s, err := p.Outgoing(ctx, m, v)
	if err == nil {
		s.Close()
	}
	return err
}

type mailTarget struct {
	MessageID     string
	MessageIDs    []string
	Destination   string
	Index, Offset int
}

func (p *Client) Invoke(ctx context.Context, in Command, v auth.Credential) (json.RawMessage, error) {
	m, err := mailboxFor(v)
	if err != nil {
		return nil, err
	}
	if in.Plan != nil {
		return p.deliver(ctx, m, v, in)
	}
	c, err := p.OpenInbox(ctx, m, v)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	switch in.Command {
	case "folders":
		return foldersResult(c, v)
	case "list", "search":
		a := mailQuery{Folder: "INBOX", Limit: 10}
		if json.Unmarshal(in.Arguments, &a) != nil {
			return nil, cc.ErrInvalidInvocation
		}
		return p.mailList(ctx, m, c, v, a)
	}
	var a mailTarget
	if json.Unmarshal(in.Arguments, &a) != nil {
		return nil, cc.ErrInvalidInvocation
	}
	if in.Method == "mail.manage" {
		return organize(c, v, in.Command, a)
	}
	if in.Command != "read" && in.Command != "download_attachment" {
		return nil, cc.ErrInvalidInvocation
	}
	ref, err := resolveMail(c, v, a.MessageID, false)
	if err != nil {
		return nil, err
	}
	request := mailFetch{command: in.Command, index: a.Index, budget: MaxSize}
	msg, err := request.fetch(c, ref.uid, v.Secret)
	if err != nil {
		return nil, err
	}
	if in.Command == "download_attachment" {
		return p.saveAttachment(ctx, msg.Files[a.Index-1], v)
	}
	return msg.content(a.MessageID, ref.folder, a.Offset, v.Secret)
}
