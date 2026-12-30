package mail

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"strings"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/connector/internal/auth"
	cc "github.com/dearsprout/sprout/internal/capabilities/connector"
	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
	"github.com/emersion/go-message"
	msgmail "github.com/emersion/go-message/mail"
	"github.com/emersion/go-smtp"
)

// A second pass over immutable, approved bytes avoids keeping an additional
// base64 copy in memory. SMTP and the Sent APPEND share all wire identifiers.
type Plan struct {
	*outgoingMail
	id, boundary string
	date         time.Time
	size         int64
	draft        bool
}

type mailCounter int64

func (n *mailCounter) Write(b []byte) (int, error) {
	*n += mailCounter(len(b))
	if *n > MaxSize {
		return 0, oversizedMail
	}
	return len(b), nil
}

const defaultMessageIDDomain = "sprout.local"

func (d *outgoingMail) wire(draft bool) (*Plan, error) {
	return d.wireForDomain(draft, defaultMessageIDDomain)
}

func (d *outgoingMail) wireForDomain(draft bool, domain string) (*Plan, error) {
	w := &Plan{outgoingMail: d, id: auth.NewID() + "@" + domain, boundary: auth.NewID(), date: time.Now(), draft: draft}
	var n mailCounter
	if err := w.encode(&n); err != nil {
		if errors.Is(err, oversizedMail) {
			return nil, err
		}
		return nil, mailInvalid("邮件格式无法编码，请检查正文和附件名")
	}
	w.size = int64(n)
	return w, nil
}

func (w *Plan) encode(dst io.Writer) error {
	var h msgmail.Header
	if w.FromName != "" {
		h.SetAddressList("From", []*msgmail.Address{{Name: w.FromName, Address: w.From}})
	} else {
		h.Set("From", w.From)
	}
	if len(w.To) > 0 {
		h.Set("To", strings.Join(w.To, ", "))
	}
	if len(w.Cc) > 0 {
		h.Set("Cc", strings.Join(w.Cc, ", "))
	}
	// Bcc is retained in editable IMAP drafts only. Neither SMTP DATA nor
	// the sent copy contains a blind-recipient header.
	if w.draft && len(w.Bcc) > 0 {
		h.Set("Bcc", strings.Join(w.Bcc, ", "))
	}
	h.SetSubject(w.Subject)
	h.SetDate(w.date)
	h.SetMessageID(w.id)
	h.SetMsgIDList("In-Reply-To", w.InReplyTo)
	h.SetMsgIDList("References", w.References)
	buf := bufio.NewWriterSize(dst, 32<<10)
	if len(w.Files) == 0 {
		h.SetContentType("text/plain", map[string]string{"charset": "utf-8"})
		h.Set("Content-Transfer-Encoding", "quoted-printable")
		body, e := message.CreateWriter(buf, h.Header)
		if e != nil {
			return e
		}
		if _, e = io.WriteString(body, w.Body); e != nil {
			return e
		}
		if e = body.Close(); e != nil {
			return e
		}
		return buf.Flush()
	}
	h.SetContentType("multipart/mixed", map[string]string{"boundary": w.boundary})
	mw, e := message.CreateWriter(buf, h.Header)
	if e != nil {
		return e
	}
	var text message.Header
	text.SetContentType("text/plain", map[string]string{"charset": "utf-8"})
	text.Set("Content-Transfer-Encoding", "quoted-printable")
	body, e := mw.CreatePart(text)
	if e != nil {
		return e
	}
	if _, e = io.WriteString(body, w.Body); e != nil {
		return e
	}
	if e = body.Close(); e != nil {
		return e
	}
	for _, f := range w.Files {
		var header message.Header
		header.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": f.Name}))
		header.Set("Content-Type", f.Type)
		header.Set("Content-Transfer-Encoding", "base64")
		part, e := mw.CreatePart(header)
		if e != nil {
			return e
		}
		if _, e = part.Write(f.data); e != nil {
			return e
		}
		if e = part.Close(); e != nil {
			return e
		}
	}
	if e = mw.Close(); e != nil {
		return e
	}
	return buf.Flush()
}

func sendMail(s *smtp.Client, w *Plan) error {
	if s.Mail(w.From, nil) != nil {
		return cc.ErrProviderUnreachable
	}
	for _, list := range [][]string{w.To, w.Cc, w.Bcc} {
		for _, addr := range list {
			if s.Rcpt(addr, nil) != nil {
				return mailInvalid("邮箱拒绝了收件人地址，请核对收件、抄送和密送地址")
			}
		}
	}
	data, err := s.Data()
	if err != nil {
		return cc.ErrProviderUnreachable
	}
	if w.encode(data) != nil || data.Close() != nil {
		return errors.Join(cc.ErrInvocationUnknown, cc.ErrMailUnknown)
	}
	return nil
}

func (w *Plan) appendTo(c *imapclient.Client, folder string) (*imap.AppendData, error) {
	flags := []imap.Flag{imap.FlagSeen}
	if w.draft {
		flags = append(flags, imap.FlagDraft)
		if w.Starred {
			flags = append(flags, imap.FlagFlagged)
		}
	}
	cmd := c.Append(folder, w.size, &imap.AppendOptions{Flags: flags})
	err := w.encode(cmd)
	closeErr := cmd.Close()
	if err != nil || closeErr != nil {
		return nil, cc.ErrInvocationUnknown
	}
	result, err := cmd.Wait()
	if err != nil {
		var status *imap.Error
		if errors.As(err, &status) && status.Type == imap.StatusResponseTypeNo {
			return nil, mailInvalid("邮箱拒绝保存邮件，请核对文件夹权限和剩余空间")
		}
		return nil, cc.ErrInvocationUnknown
	}
	return result, nil
}

func (p *Client) deliver(ctx context.Context, m Mailbox, v auth.Credential, in Command) (json.RawMessage, error) {
	w := in.Plan
	var err error
	var c *imapclient.Client
	var old mailRef
	var drafts, trash string
	if w.draft || in.Command == "send_draft" {
		c, err = p.OpenInbox(ctx, m, v)
		if err != nil {
			return nil, err
		}
		defer c.Close()
		fs, e := listMailFolders(c, v, false)
		if e != nil {
			return nil, e
		}
		drafts, e = fs.unique("drafts")
		if e != nil {
			return nil, e
		}
		if in.Command != "create_draft" {
			var target mailTarget
			if json.Unmarshal(in.Arguments, &target) != nil {
				return nil, cc.ErrInvalidInvocation
			}
			old, e = resolveMail(c, v, target.MessageID, true)
			if e != nil {
				return nil, e
			}
			if old.folder != drafts {
				return nil, ErrNotDraft
			}
			trash, e = fs.unique("trash")
			if e != nil {
				return nil, e
			}
			if !canMove(c) {
				return nil, unsafeMove
			}
			current, e := fetchDraft(c, old.uid, v.Secret, MaxSize)
			if e != nil {
				return nil, e
			}
			if !hasFlag(current.flags, imap.FlagDraft) || hasFlag(current.flags, imap.FlagDeleted) {
				return nil, ErrNotDraft
			}
			if current.digest != w.Source || hasFlag(current.flags, imap.FlagFlagged) != w.Starred {
				return nil, ErrApprovalChanged
			}
		}
	}
	if w.draft {
		saved, e := w.appendTo(c, drafts)
		if e != nil {
			return nil, e
		}
		out := map[string]any{"saved": true, "folder": drafts}
		if saved.UID != 0 && saved.UIDValidity != 0 {
			out["messageId"] = MessageID(v, drafts, saved.UIDValidity, saved.UID)
		}
		if old.uid != 0 {
			if e = retireDraft(c, old, trash); e != nil {
				return nil, cc.ErrInvocationUnknown
			}
		}
		return json.Marshal(out)
	}
	s, e := p.Outgoing(ctx, m, v)
	if e != nil {
		return nil, e
	}
	defer s.Close()
	if err = sendMail(s, w); err != nil {
		return nil, err
	}
	// SMTP has confirmed acceptance. Subsequent IMAP errors must never
	// report a failed send or invite a retry.
	out := map[string]any{"sent": true}
	if old.uid != 0 && retireDraft(c, old, trash) != nil {
		out["draftWarning"] = "已发送，原草稿清理未确认，请核对草稿箱，不要重发"
	}
	out["sentCopy"] = p.sentCopy(ctx, m, v, w)
	if out["sentCopy"] == "unknown" {
		out["warning"] = "邮件已发送，已发送文件夹中的副本未确认，请核对，不要重发"
	}
	return json.Marshal(out)
}

func retireDraft(c *imapclient.Client, r mailRef, trash string) error {
	set := imap.UIDSetNum(r.uid)
	if e := verifyTargets(c, set, true); e != nil {
		return e
	}
	return transfer(c, set, trash, false)
}

func (p *Client) sentCopy(ctx context.Context, m Mailbox, v auth.Credential, w *Plan) string {
	if m.id == "gmail" {
		// Gmail manages Sent for SMTP submissions, even before it is searchable.
		return "provider"
	}
	// Keep time for returning the SMTP success, including when IMAP stalls.
	if deadline, ok := ctx.Deadline(); ok {
		if time.Until(deadline) <= time.Second {
			return "unknown"
		}
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, deadline.Add(-500*time.Millisecond))
		defer cancel()
	}
	c, e := p.OpenInbox(ctx, m, v)
	if e != nil {
		return "unknown"
	}
	defer c.Close()
	fs, e := listMailFolders(c, v, false)
	if e != nil {
		return "unknown"
	}
	sent, e := fs.unique("sent")
	if e != nil {
		return "unknown"
	}
	if _, e = selectMail(c, sent, false); e != nil {
		return "unknown"
	}
	q := imap.SearchCriteria{Header: []imap.SearchCriteriaHeaderField{{Key: "Message-ID", Value: "<" + w.id + ">"}}}
	// Give the provider up to five seconds to index its own copy. If
	// the call cannot accommodate a final check, do not risk a duplicate.
	start := time.Now()
	// A single hung SEARCH must not occupy the entire mail timeout. Stop
	// this timer before APPEND, which has its own remaining call budget.
	checkCtx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	stop := context.AfterFunc(checkCtx, func() { _ = c.Close() })
	defer stop()
	deadline, bounded := ctx.Deadline()
	for _, delay := range []time.Duration{0, time.Second, 3 * time.Second, 5 * time.Second} {
		at := start.Add(delay)
		if checkCtx.Err() != nil || bounded && deadline.Before(at.Add(time.Second)) {
			return "unknown"
		}
		if wait := time.Until(at); wait > 0 {
			select {
			case <-checkCtx.Done():
				return "unknown"
			case <-time.After(wait):
			}
		}
		ids, err := searchUIDs(c, q)
		if err != nil {
			return "unknown"
		}
		if len(ids) > 0 {
			return "existing"
		}
	}
	if !stop() || checkCtx.Err() != nil || bounded && time.Until(deadline) < time.Second {
		return "unknown"
	}
	if _, e = w.appendTo(c, sent); e != nil {
		return "unknown"
	}
	return "appended"
}
