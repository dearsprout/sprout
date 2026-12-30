// Package tools exposes the assistant's synced mail to foreground chat.
package tools

import (
	"context"
	"errors"
	"strings"
	"time"

	mb "github.com/dearsprout/sprout/internal/features/mailbox/contract"
	roles "github.com/dearsprout/sprout/internal/features/roles/contract"
	tooldata "github.com/dearsprout/sprout/internal/features/tool/contract"
	work "github.com/dearsprout/sprout/internal/features/work/contract"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
	"github.com/dearsprout/sprout/internal/shared/record"
)

type Reader interface {
	Status(context.Context) (mb.MailboxState, error)
	Threads(context.Context, string, int) (mb.MailboxPage, error)
	Thread(context.Context, string) (mb.MailboxThread, error)
}

const (
	maxThreads  = 10
	maxMessages = 6
)

type TextCheck func(address, subject, body string) bool

func Register(r *roles.Registration, reader Reader, safe TextCheck) {
	if reader == nil || safe == nil {
		return
	}
	fields := []rttool.Field{
		{Name: "limit", Kind: "integer", Schema: map[string]any{"type": "integer", "minimum": 1, "maximum": maxThreads}},
		{Name: "thread_id", Kind: "string", MaxBytes: 128},
	}
	policy := tooldata.Use(tooldata.Parallel, tooldata.Foreground, tooldata.Deferred, tooldata.Standard, tooldata.Show(tooldata.Plain, "查看助理邮箱", "正在查看助理邮箱", tooldata.NoActivity))
	entry := roles.MakeEntry("mailbox.read", "tools/mailbox-read", policy, fields, func(ctx context.Context, _ roles.Invocation, args rttool.Arguments) (any, error) {
		id, limit := strings.TrimSpace(args.Text("thread_id")), args.Integer("limit")
		if args.Has("thread_id") && (id == "" || args.Has("limit")) {
			return nil, rttool.InputError("thread_id 请填往来列表中的 id，不能与 limit 同传")
		}
		if args.Has("limit") && (limit < 1 || limit > maxThreads) {
			return nil, rttool.InputError("limit 请填 1 到 10 的整数")
		}
		state, err := reader.Status(ctx)
		if err != nil {
			return nil, err
		}
		out := map[string]any{"state": state.State, "description": state.Description}
		if state.State == "unbound" {
			out["description"] = "尚未绑定助理邮箱，可在助理面板的「邮箱」里设置。"
			return out, nil
		}
		out["address"] = state.Address
		if state.State == mb.PendingVerification {
			if state.ErrorCode != "signup_unknown" {
				out["description"] = "请在助理面板的「邮箱」里完成验证。"
			}
			return out, nil
		}
		if state.LastSyncedAt != nil {
			out["lastSyncedAt"] = state.LastSyncedAt
		}
		switch {
		case limit > 0:
			page, err := reader.Threads(ctx, "", int(limit))
			if err != nil {
				return nil, err
			}
			items := make([]mb.MailboxSummary, 0, len(page.Items))
			for _, v := range page.Items {
				if reason := safe.withheld(v.Reason, v.Counterpart, v.Subject, v.Snippet); reason != "" {
					v.Counterpart, v.Subject, v.Snippet, v.Reason = "", "", "", reason
				}
				v.Subject = roles.Trim(v.Subject, 512)
				items = append(items, v)
			}
			out["items"], out["more"] = items, page.NextCursor != ""
		case id != "":
			thread, err := reader.Thread(ctx, id)
			if errors.Is(err, record.ErrNotFound) {
				return nil, rttool.InputError("找不到这条邮件往来，请重新查看列表")
			}
			if err != nil {
				return nil, err
			}
			start := max(0, len(thread.Messages)-maxMessages)
			messages := make([]message, 0, len(thread.Messages)-start)
			for _, m := range thread.Messages[start:] {
				messages = append(messages, safe.project(m))
			}
			out["thread_id"], out["messages"], out["omittedEarlier"] = thread.ID, messages, start
		}
		return out, nil
	})
	entry.Allowed = func(w work.Work) bool { return w.ForegroundText() && !w.Background }
	entry.Quoted = true
	r.Entries.Set(entry.Spec.Name, entry)
}

func (safe TextCheck) withheld(reason, address, subject, body string) string {
	switch reason {
	case mb.WithheldSensitive, mb.WithheldUnreadable, mb.Quarantined:
		return reason
	}
	if !safe(address, subject, body) {
		return mb.WithheldSensitive
	}
	return ""
}

// Project only delivered content. Thread also contains drafts and approval data.
type message struct {
	ReceivedAt  time.Time `json:"receivedAt"`
	Status      string    `json:"status"`
	Reason      string    `json:"reason,omitempty"`
	From        string    `json:"from,omitempty"`
	Subject     string    `json:"subject,omitempty"`
	Body        string    `json:"body,omitempty"`
	ReplyStatus string    `json:"replyStatus,omitempty"`
	SentReply   string    `json:"sentReply,omitempty"`
}

func (safe TextCheck) project(m mb.MailboxMessage) message {
	v := message{ReceivedAt: m.ReceivedAt, Status: m.Status, Reason: m.Reason}
	if reason := safe.withheld(m.Reason, m.From, m.Subject, m.Body); reason != "" {
		v.Reason = reason
		return v
	}
	v.From, v.Subject, v.Body = m.From, roles.Trim(m.Subject, 512), roles.Trim(m.Body, 3<<10)
	v.ReplyStatus = m.ReplyStatus
	if m.ReplyStatus == "sent" {
		if safe(m.From, m.Subject, m.ReplyBody) {
			v.SentReply = roles.Trim(m.ReplyBody, 2<<10)
		} else {
			v.SentReply = mb.WithheldSensitive
		}
	}
	return v
}
