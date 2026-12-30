package mailbox

import (
	"context"
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"time"

	mb "github.com/dearsprout/sprout/internal/features/mailbox/contract"
	"github.com/dearsprout/sprout/internal/shared/record"
)

// These are receiving ADMDs, never derived from the sender, an MX lookup
// or a custom server name. See docs/tech/mailbox.md for the trace samples.
var receivers = map[string]struct{ authserv, by string }{
	"gmail": {"mx.google.com", "mx.google.com"},
	"qq":    {"mx.qq.com", ".qq.com"},
	"163":   {}, "126": {}, "icloud": {}, "custom": {},
}
var hopBy = regexp.MustCompile(`(?i)\bby\s+([a-z0-9.-]+)(?:\s|;|$)`)

func supportsVerification(provider string) bool {
	return provider == mb.AgentMail || receivers[provider].authserv != ""
}

func senderVerified(provider string, in *mb.Incoming) bool {
	if provider != mb.AgentMail {
		return verified(provider, in.From, in.ReceivedHop, in.AuthResults)
	}
	_, domain, ok := strings.Cut(in.From, "@")
	if !ok || domain == "" || in.MessageID == "" || in.Labels == nil {
		return false
	}
	auth := in.Authentication
	return auth.DMARC == "pass" && strings.EqualFold(auth.DMARCDomain, domain) ||
		auth.DKIM == "pass" && strings.EqualFold(auth.DKIMDomain, domain)
}

func restrictedLabel(label string) bool {
	switch strings.ToLower(strings.TrimSpace(label)) {
	case "spam", "blocked", "unauthenticated":
		return true
	}
	return false
}

// Ignore parenthesized comments (including nested ones). An unmatched
// delimiter or quoted property is ambiguous and fails closed.
func uncomment(v string) string {
	var out strings.Builder
	depth := 0
	for _, r := range v {
		switch r {
		case '(':
			depth++
			out.WriteByte(' ')
		case ')':
			depth--
			if depth < 0 {
				return ""
			}
		case '"', '\\':
			return ""
		default:
			if depth == 0 {
				out.WriteRune(r)
			}
		}
	}
	if depth != 0 {
		return ""
	}
	return strings.ToLower(out.String())
}
func verified(provider, from, hop, result string) bool {
	receiver := receivers[provider]
	hop = strings.TrimSpace(uncomment(hop))
	if !strings.HasPrefix(hop, "from ") || len(hopBy.FindAllStringIndex(hop, 2)) != 1 {
		return false
	}
	by := hopBy.FindStringSubmatch(hop)
	if receiver.authserv == "" || len(by) != 2 || !(by[1] == receiver.by || strings.HasPrefix(receiver.by, ".") && strings.HasSuffix(by[1], receiver.by)) {
		return false
	}
	parts := strings.Split(uncomment(result), ";")
	if strings.TrimSpace(parts[0]) != receiver.authserv {
		return false
	}
	_, domain, ok := strings.Cut(strings.ToLower(from), "@")
	if !ok || domain == "" {
		return false
	}
	for _, part := range parts[1:] {
		fields := strings.Fields(part)
		if len(fields) < 2 || fields[0] != "dmarc=pass" && fields[0] != "dkim=pass" {
			continue
		}
		props := map[string]string{}
		for _, item := range fields[1:] {
			k, v, ok := strings.Cut(item, "=")
			if !ok || k == "" || v == "" || props[k] != "" {
				return false
			}
			props[k] = v
		}
		if fields[0] == "dmarc=pass" && props["header.from"] == domain {
			return true
		}
		// header.i identifies the signer identity, not the signing domain.
		if fields[0] == "dkim=pass" && props["header.d"] == domain {
			return true
		}
	}
	return false
}

var quoteMarker = regexp.MustCompile(`(?im)^[\t ]*(?:[>＞]|-{2,}\s*(?:original message|forwarded message|原始邮件|原邮件|转发邮件|转发的邮件)|on .{1,600}wrote\s*:|.{0,400}写道[：:]|(?:from|发件人|发送自|转发邮件|转发的邮件|begin forwarded message)[：:]|_{5,})`)

func splitBody(body, outer string) (string, string) {
	outer = strings.ReplaceAll(outer, "\r\n", "\n")
	if where := quoteMarker.FindStringIndex(outer); where != nil {
		outer = outer[:where[0]]
	}
	outer = strings.TrimSpace(outer)
	body = strings.TrimSpace(strings.ReplaceAll(body, "\r\n", "\n"))
	if !strings.HasPrefix(body, outer) {
		return "", body
	}
	return outer, strings.TrimSpace(body[len(outer):])
}
func (s *Service) classify(ctx context.Context, a mb.Account, in *mb.Incoming) {
	in.ID = record.NewID()
	if in.ReceivedAt.IsZero() {
		in.ReceivedAt = time.Now().UTC()
	}
	in.Source = "external"
	in.Status = "received"
	local, _, _ := strings.Cut(strings.ToLower(in.From), "@")
	switch {
	case in.Reason != "":
		in.Status = "skipped"
		return
	case strings.EqualFold(in.From, a.Address):
		in.Status, in.Reason = "skipped", "助理自己发出的邮件"
	case in.Auto || local == "mailer-daemon" || local == "postmaster":
		in.Status, in.Reason = "skipped", "自动回复、群发邮件或退信"
	case a.Provider == mb.AgentMail && slices.ContainsFunc(in.Labels, restrictedLabel):
		in.Status, in.Reason = "skipped", "AgentMail 将这封信标为垃圾邮件、已拦截或未通过认证"
	case !slices.Contains(a.OwnerAddresses, in.From):
		in.Reason = "发件地址未登记为本人"
	case !supportsVerification(a.Provider):
		in.Reason = "收信服务商暂不支持本人验证"
	case !senderVerified(a.Provider, in):
		in.Reason = "缺少可信验证结果，或发件域验证未通过"
	default:
		in.Source = "owner"
	}
	body := in.Body
	if in.Source == "owner" {
		in.Outer, body = splitBody(in.Body, in.Outer)
		if in.Outer == "" {
			in.Status, in.Reason = "skipped", "未找到本人撰写的正文"
		}
	} else {
		in.Outer = ""
	}
	// External content never becomes a command, even when inspection is off.
	data, _ := json.Marshal([]any{in.Subject, in.From, body, in.Attachments})
	if s.review != nil && s.review(ctx, in.ID, string(data)) != nil {
		in.Body, in.Subject, in.Outer = "", "", ""
		in.Attachments = []mb.MailboxAttachment{}
		in.Status, in.Reason = "skipped", mb.Quarantined
	}
	in.Snippet = mb.Snippet(in.Body)
}
