package mail

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"mime"
	"slices"
	"strings"
	"unicode"

	cc "github.com/dearsprout/sprout/internal/capabilities/connector"
	"github.com/emersion/go-imap/v2"
	msgmail "github.com/emersion/go-message/mail"
)

type outgoingMail struct {
	From                  string
	FromName              string `json:",omitempty"`
	To, Cc, Bcc           []string
	Subject, Body         string
	Files                 []mailAttachment
	InReplyTo, References []string
	Source                [sha256.Size]byte
	OriginalFiles         int
	Starred               bool
}

func (d *outgoingMail) Binding() [sha256.Size]byte {
	// The MIME boundary, date and outgoing Message-ID vary between renders.
	// Bind the semantic fields and exact attachment bytes instead.
	h := sha256.New()
	_ = json.NewEncoder(h).Encode(d)
	for _, file := range d.Files {
		digest := sha256.Sum256(file.data)
		h.Write(digest[:])
	}
	return [sha256.Size]byte(h.Sum(nil))
}

var mailActions = map[string]string{
	"send": "发送邮件", "reply": "回复邮件", "reply_all": "回复全部", "forward": "转发邮件", "send_draft": "发送草稿",
	"create_draft": "创建草稿", "update_draft": "修改草稿", "delete_draft": "把草稿移到已删除",
	"mark_read": "标为已读", "mark_unread": "标为未读", "star": "加星标", "unstar": "取消星标", "move": "移动邮件", "copy": "复制邮件", "archive": "归档邮件", "trash": "移到已删除",
}

func (d *outgoingMail) summary(cmd string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "邮箱 · %s\n发件账号：%s\n收件人：%s\n抄送：%s\n密送：%s\n主题：%s\n附件：%d 个",
		mailActions[cmd], d.From, strings.Join(d.To, ", "), strings.Join(d.Cc, ", "), strings.Join(d.Bcc, ", "), d.Subject, len(d.Files))
	for i, f := range d.Files {
		label := ""
		if cmd == "forward" && i < d.OriginalFiles {
			label = "原信附件 · "
		}
		fmt.Fprintf(&b, "\n%s%s（%d 字节）", label, f.Name, f.Size)
	}
	b.WriteString("\n正文：\n")
	b.WriteString(d.Body)
	return b.String()
}

func (p *Client) Prepare(ctx context.Context, cmd *Command) (string, error) {
	p.Mu.Lock()
	v, err := p.File.Load()
	p.Mu.Unlock()
	if err != nil || v.Revision != cmd.Revision || v.NeedsReauth || v.Secret == "" {
		return "", cc.ErrConnect
	}
	m, err := mailboxFor(v)
	if err != nil {
		return "", err
	}
	var a struct {
		cc.MailDraft
		mailTarget
	}
	if json.Unmarshal(cmd.Arguments, &a) != nil {
		return "", cc.ErrInvalidInvocation
	}
	if cmd.Method == "mail.manage" && cmd.Command != "create_draft" && cmd.Command != "update_draft" {
		text := "邮箱 · " + mailActions[cmd.Command] + "\n账号：" + v.Address
		if len(a.MessageIDs) > 0 {
			text += fmt.Sprintf("\n共 %d 封", len(a.MessageIDs))
		}
		if a.Destination != "" {
			text += "\n目标：" + a.Destination
		}
		if _, e := safeMail(text, v.Secret); e != nil {
			return "", e
		}
		return text, nil
	}
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	d := &outgoingMail{From: v.Address, To: a.To, Cc: a.Cc, Bcc: a.Bcc, Subject: a.Subject, Body: a.Body}
	if a.MessageID != "" {
		c, e := p.OpenInbox(ctx, m, v)
		if e != nil {
			return "", e
		}
		defer c.Close()
		ref, e := resolveMail(c, v, a.MessageID, false)
		if e != nil {
			return "", e
		}
		var source *Received
		draft := cmd.Command == "send_draft" || cmd.Command == "update_draft"
		if draft {
			source, e = fetchDraft(c, ref.uid, v.Secret, MaxSize)
		} else {
			request := mailFetch{command: cmd.Command, budget: MaxSize}
			source, e = request.fetch(c, ref.uid, v.Secret)
		}
		if e != nil {
			return "", e
		}
		d.Source = source.digest
		if draft {
			if !hasFlag(source.flags, imap.FlagDraft) || hasFlag(source.flags, imap.FlagDeleted) {
				return "", ErrNotDraft
			}
			fs, e := listMailFolders(c, v, false)
			if e != nil {
				return "", e
			}
			if e = checkDraftFolder(fs, ref); e != nil {
				return "", e
			}
			if e = d.mergeDraft(source, cmd.Arguments); e != nil {
				return "", e
			}
		} else if e = d.quote(source, cmd.Command); e != nil {
			return "", e
		}
	}
	remaining := MaxSize
	for _, a := range d.Files {
		remaining -= len(a.data)
	}
	for _, name := range a.Attachments {
		file, e := p.localAttachment(name, remaining, v.Secret)
		if e != nil {
			return "", e
		}
		remaining -= len(file.data)
		file.Index = len(d.Files) + 1
		d.Files = append(d.Files, file)
	}
	if err = d.validate(cmd.Method == "mail.send"); err != nil {
		return "", err
	}
	text := d.summary(cmd.Command)
	if _, e := safeMail(text, v.Secret); e != nil {
		return "", e
	}
	cmd.Plan, err = d.wire(cmd.Method != "mail.send")
	return text, err
}

func (d *outgoingMail) validate(sending bool) error {
	count := 0
	for _, list := range [][]string{d.To, d.Cc, d.Bcc} {
		count += len(list)
		for _, addr := range list {
			if !cc.MailAddress(addr).Valid() {
				return mailInvalid("地址无法完整识别，请在邮箱中核对")
			}
		}
	}
	if sending && count == 0 || count > cc.MaxMailRecipients {
		return mailInvalid("发送时请确认有收件人，收件、抄送和密送合计最多 50 个地址")
	}
	if len(d.Files) > 50 || len(d.Subject) > 4096 || len(d.Body) > 128<<10 {
		return mailInvalid("邮件内容过长或附件超过 50 个，无法完整审批，请在邮箱中处理")
	}
	for _, line := range slices.Concat(d.InReplyTo, d.References) {
		if strings.ContainsAny(line, "\r\n\x00<>") {
			return mailInvalid("原信的引用标识无效，请在邮箱中处理")
		}
	}
	if strings.IndexFunc(d.Subject, unicode.IsControl) >= 0 || strings.ContainsAny(d.Subject, "\u2028\u2029") {
		return mailInvalid("主题含有换行或控制字符，请在邮箱中处理")
	}
	for _, f := range d.Files {
		if mime.FormatMediaType(f.Type, nil) == "" {
			return mailInvalid("附件格式无法保存，请在邮箱中处理")
		}
	}
	return nil
}

func (d *outgoingMail) mergeDraft(src *Received, raw json.RawMessage) error {
	if src.complex || !src.plain || src.header.Get("Reply-To") != "" || len(src.header["Subject"]) > 1 {
		return mailInvalid("草稿包含 HTML、特殊回复地址或其他无法原样保留的格式，请在邮箱中编辑或发送")
	}
	from, e := src.addresses("From")
	if e != nil || len(from) > 1 || len(from) == 1 && !strings.EqualFold(from[0], d.From) {
		return mailInvalid("草稿发件人与当前账号不一致，请到邮箱核对")
	}
	var supplied map[string]json.RawMessage
	if json.Unmarshal(raw, &supplied) != nil {
		return cc.ErrInvalidInvocation
	}
	for key, dest := range map[string]*[]string{"To": &d.To, "Cc": &d.Cc, "Bcc": &d.Bcc} {
		if supplied[strings.ToLower(key)] == nil {
			if *dest, e = src.addresses(key); e != nil {
				return e
			}
		}
	}
	if supplied["subject"] == nil {
		d.Subject = src.Subject
	}
	if supplied["body"] == nil {
		d.Body = src.Body
	}
	if supplied["attachments"] == nil {
		d.Files = src.Files
	}
	d.Starred = hasFlag(src.flags, imap.FlagFlagged)
	h := msgmail.HeaderFromMap(src.header)
	if d.References, e = h.MsgIDList("References"); e != nil {
		return mailInvalid("草稿的引用链无法识别，请在邮箱中处理")
	}
	if d.InReplyTo, e = h.MsgIDList("In-Reply-To"); e != nil {
		return mailInvalid("草稿的回复标识无法识别，请在邮箱中处理")
	}
	return nil
}

func (d *outgoingMail) quote(src *Received, cmd string) error {
	from, e := src.addresses("From")
	if e != nil {
		return e
	}
	to, e := src.addresses("To")
	if e != nil {
		return e
	}
	ccList, e := src.addresses("Cc")
	if e != nil {
		return e
	}
	if cmd == "forward" {
		d.Subject = "Fwd: " + src.Subject
		d.Files = src.Files
		d.OriginalFiles = len(src.Files)
		d.Body += fmt.Sprintf("\n\n---------- 转发邮件 ----------\n发件人：%s\n日期：%s\n主题：%s\n收件人：%s\n抄送：%s\n\n%s", strings.Join(from, ", "), src.header.Get("Date"), src.Subject, strings.Join(to, ", "), strings.Join(ccList, ", "), src.Body)
		return nil
	}
	reply, e := src.addresses("Reply-To")
	if e != nil {
		return e
	}
	if len(reply) == 0 {
		reply = from
	}
	if len(reply) == 0 {
		return mailInvalid("找不到回复地址，请核对原信")
	}
	seen := map[string]bool{}
	if cmd == "reply_all" {
		seen[strings.ToLower(d.From)] = true
	}
	add := func(dst *[]string, addresses []string) {
		for _, a := range addresses {
			k := strings.ToLower(a)
			if !seen[k] {
				*dst = append(*dst, a)
				seen[k] = true
			}
		}
	}
	add(&d.To, reply)
	if cmd == "reply_all" {
		add(&d.To, to)
		add(&d.Cc, ccList)
	}
	h := msgmail.HeaderFromMap(src.header)
	id, e := h.MessageID()
	if e != nil || id == "" {
		return mailInvalid("原信缺少有效的 Message-ID，请在邮箱中回复")
	}
	d.InReplyTo = []string{id}
	d.References, e = h.MsgIDList("References")
	if e == nil && len(d.References) == 0 {
		d.References, e = h.MsgIDList("In-Reply-To")
	}
	if e != nil {
		return mailInvalid("原信的引用链无法识别，请在邮箱中回复")
	}
	d.References = append(d.References, id)
	d.Subject = src.Subject
	if !strings.HasPrefix(strings.ToLower(d.Subject), "re:") {
		d.Subject = "Re: " + d.Subject
	}
	d.Body += "\n\n" + src.header.Get("Date") + "，" + strings.Join(from, ", ") + " 写道：\n> " + strings.ReplaceAll(src.Body, "\n", "\n> ")
	return nil
}
