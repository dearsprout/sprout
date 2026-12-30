package mailbox

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"time"

	mb "github.com/dearsprout/sprout/internal/features/mailbox/contract"
	prompts "github.com/dearsprout/sprout/internal/features/prompts/contract"
	roles "github.com/dearsprout/sprout/internal/features/roles/contract"
	work "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/hook"
	"github.com/dearsprout/sprout/internal/shared/record"
)

type runStore interface {
	CheckScheduledReads(context.Context, work.Work) error
	MailContext(context.Context, work.Work) (mb.Context, error)
	FinishMailbox(context.Context, work.Work, mb.Outcome) error
}

func Blueprint(ctx context.Context, r *roles.Role) error {
	w := r.Work
	store, ok := r.Store.(runStore)
	if !ok || !w.BackgroundSilent || !w.Scheduled || w.Kind != mb.Kind {
		return record.ErrInvalid
	}
	data, err := store.MailContext(ctx, w)
	if err != nil {
		return err
	}
	r.Static(prompts.Resolve(ctx, "mailbox/owner") + r.AssistantIdentity(ctx))
	if len(r.Registry.Specs(ctx, w)) == 0 {
		r.Plain(ctx)
	} else if err = r.DeclareTools(ctx, false); err != nil {
		return err
	}
	r.Agent.ReviewInput = append([]agent.InputReviewer{func(ctx context.Context, _ agent.InputReview) (hook.Decision, error) {
		if agent.Current(ctx).Cursor.ToolCalls > 0 {
			if err := store.CheckScheduledReads(ctx, w); err != nil {
				return hook.Decision{Verdict: hook.Deny}, err
			}
		}
		return hook.Decision{Verdict: hook.Next}, nil
	}}, r.Agent.ReviewInput...)
	if w.Resume == nil {
		_, quote := splitBody(data.Message.Body, w.Text)
		materials, _ := json.Marshal(map[string]any{"prior": data.Prior, "subject": data.Message.Subject, "quoted": quote, "attachments": data.Message.Attachments})
		r.Input.History = []agent.Item{agent.Text("user", string(materials)).WithQuoted(true)}
	}
	r.Input.Input = []agent.Item{agent.Text("user", w.Text)}
	r.OnStop(func(ctx context.Context, e hook.Payload) (hook.Decision, error) {
		out, err := outcome(e.Text, w.Text, data.Message)
		if err != nil {
			return hook.Decision{}, r.Store.Finish(ctx, w, "", "invalid mailbox result")
		}
		return hook.Decision{}, store.FinishMailbox(ctx, w, out)
	})
	return nil
}
func outcome(raw, command string, m mb.MailboxMessage) (mb.Outcome, error) {
	var v struct{ Result, ReplyBody, ReplyRequest string }
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.DisallowUnknownFields()
	if dec.Decode(&v) != nil || !errors.Is(dec.Decode(new(any)), io.EOF) || strings.TrimSpace(v.Result) == "" || len([]rune(v.Result)) > 1200 || strings.ContainsRune(v.Result, 0) {
		return mb.Outcome{}, record.ErrInvalid
	}
	out := mb.Outcome{Result: strings.TrimSpace(v.Result)}
	if strings.TrimSpace(v.ReplyBody) == "" {
		return out, nil
	}
	if strings.TrimSpace(v.ReplyRequest) == "" || !strings.Contains(command, v.ReplyRequest) || len(v.ReplyBody) > 16<<10 || strings.ContainsRune(v.ReplyBody, 0) {
		return mb.Outcome{}, record.ErrInvalid
	}
	if m.MessageID == "" {
		out.Result += "\n原信缺少有效的邮件标识，无法回复。"
		return out, nil
	}
	subject := m.Subject
	if !strings.HasPrefix(strings.ToLower(subject), "re:") {
		subject = "Re: " + subject
	}
	out.Draft = &mb.MailboxApproval{ID: record.NewID(), MessageID: m.ID, To: m.From, Subject: subject, Body: v.ReplyBody, InReplyTo: m.MessageID, ExpiresAt: time.Now().UTC().Add(mb.ApprovalTTL)}
	return out, nil
}
