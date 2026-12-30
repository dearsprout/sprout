package mail

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/mail"
	"net/url"
	"strings"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/connector/internal/auth"
	mb "github.com/dearsprout/sprout/internal/features/mailbox/contract"
)

func agentMailClient(dial Dial) *http.Client {
	if dial == nil {
		return nil
	}
	return &http.Client{
		Timeout: 15 * time.Second,
		Transport: &http.Transport{
			DialContext: dial, TLSClientConfig: mailTLS("api.agentmail.to"),
			TLSHandshakeTimeout: 5 * time.Second, IdleConnTimeout: 30 * time.Second,
			MaxResponseHeaderBytes: 32 << 10,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// Do not forward transport errors or API responses. They can contain a
// credential, OTP, email address or message content.
func (d *AssistantMail) agentCall(ctx context.Context, path, key string, fields map[string]string, result any) error {
	failure := mb.ErrSignupUnavailable
	if path == "/agent/sign-up" {
		failure = mb.ErrSignupUnknown
	}
	if d.agentMail == nil {
		return mb.ErrSignupUnavailable
	}
	method, limit := http.MethodGet, int64(4<<20)
	var body io.Reader
	if fields != nil {
		method, limit = http.MethodPost, 64<<10
		data, _ := json.Marshal(fields)
		body = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, "https://api.agentmail.to/v0"+path, body)
	if err != nil {
		return failure
	}
	req.Header.Set("User-Agent", "")
	if fields != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	resp, err := d.agentMail.Do(req)
	if err != nil {
		return failure
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil || int64(len(data)) > limit {
		return failure
	}
	if resp.StatusCode >= 400 && resp.StatusCode < 500 && resp.StatusCode != http.StatusRequestTimeout {
		return agentRejection(path, resp.StatusCode, data)
	}
	if resp.StatusCode != http.StatusOK || json.Unmarshal(data, result) != nil {
		return failure
	}
	return nil
}

func agentRejection(path string, status int, data []byte) error {
	var e struct {
		Code, Message string
		Errors        []struct{ Message string }
	}
	_ = json.Unmarshal(data, &e)
	var details strings.Builder
	details.WriteString(e.Code + " " + e.Message)
	for _, item := range e.Errors {
		details.WriteString(" " + item.Message)
	}
	detail := strings.ToLower(details.String())
	contains := func(values ...string) bool {
		for _, value := range values {
			if strings.Contains(detail, value) {
				return true
			}
		}
		return false
	}
	switch {
	case path == "/agent/verify" && (e.Code == "limit_exceeded" || contains("attempt") && contains("exceed", "too many", "too_many", "maximum", "exhausted", "no attempts")):
		return mb.ErrOTPLimit
	case status == http.StatusTooManyRequests:
		return mb.ErrRateLimit
	case path == "/agent/sign-up":
		switch {
		case contains("domain", "blocklist"):
			return mb.ErrSignupDomain
		case status == http.StatusConflict || contains("taken", "already_exists", "already in use", "already exists", "not available"):
			return mb.ErrSignupTaken
		}
		return mb.ErrSignupRejected
	case status == http.StatusUnauthorized || e.Code == "missing_permission" || e.Code == "unknown_api_key" || e.Code == "api_key_expired":
		return mb.ErrSignupKey
	case path == "/agent/verify":
		if contains("expir") {
			return mb.ErrOTPExpired
		}
		return mb.ErrOTPInvalid
	}
	return mb.ErrSignupRejected
}

func (d *AssistantMail) Signup(ctx context.Context, a mb.Account) error {
	if _, err := accountMailbox(a); err != nil || a.Provider != mb.AgentMail || !validMailboxKey.MatchString(a.Key) || a.HumanEmail == "" {
		return mb.ErrSignupInput
	}
	if err := d.checkDirectory(); err != nil {
		return err
	}
	var reply struct {
		Inbox string `json:"inbox_id"`
		Key   string `json:"api_key"`
	}
	fields := map[string]string{"username": strings.TrimSuffix(a.Address, "@agentmail.to"), "human_email": a.HumanEmail}
	if err := d.agentCall(ctx, "/agent/sign-up", "", fields, &reply); err != nil {
		return err
	}
	if reply.Inbox != a.Address || len(reply.Key) == 0 || len(reply.Key) > 4096 || strings.IndexFunc(reply.Key, func(r rune) bool { return r <= 32 || r > 126 }) >= 0 {
		return mb.ErrSignupUnknown
	}
	v := auth.Credential{Variant: mb.AgentMail, Address: a.Address, Revision: a.Key, Secret: reply.Key}
	if d.file(a.Key).Save(v) != nil {
		return mb.ErrSignupUnknown
	}
	return nil
}

func (d *AssistantMail) HasSignup(a mb.Account) bool {
	_, _, err := d.credentials(a)
	return a.Provider == mb.AgentMail && err == nil
}

func (d *AssistantMail) VerifySignup(ctx context.Context, a mb.Account, code string) error {
	_, v, err := d.credentials(a)
	if err != nil || a.Provider != mb.AgentMail {
		return mb.ErrSignupUnknown
	}
	var reply struct{ Verified bool }
	if err := d.agentCall(ctx, "/agent/verify", v.Secret, map[string]string{"otp_code": code}, &reply); err != nil {
		return err
	}
	if !reply.Verified {
		return mb.ErrOTPInvalid
	}
	return nil
}

func (d *AssistantMail) ResendSignup(ctx context.Context, a mb.Account) error {
	_, v, err := d.credentials(a)
	if err != nil || a.Provider != mb.AgentMail {
		return mb.ErrSignupUnknown
	}
	var reply struct {
		HumanEmail string `json:"human_email"`
	}
	if err := d.agentCall(ctx, "/agent/human", v.Secret, map[string]string{"human_email": a.HumanEmail}, &reply); err != nil {
		return err
	}
	if !strings.EqualFold(reply.HumanEmail, a.HumanEmail) {
		return mb.ErrSignupUnavailable
	}
	return nil
}

// A sender can reuse a Message-ID. Match the mailbox, exact RFC identifier,
// From, subject and the content used for instructions before accepting
// authentication for this IMAP delivery. Never use a thread or list match.
func (d *AssistantMail) authenticateAgentMail(ctx context.Context, v auth.Credential, in *mb.Incoming, plain bool) {
	id := "<" + in.MessageID + ">"
	var msg struct {
		Inbox                     string `json:"inbox_id"`
		ID                        string `json:"message_id"`
		From, Subject, Text, HTML string
		Labels                    []string
		Auth                      mb.Authentication `json:"authentication_results"`
	}
	path := "/inboxes/" + url.PathEscape(v.Address) + "/messages/" + url.PathEscape(id)
	if d.agentCall(ctx, path, v.Secret, nil, &msg) != nil || msg.Inbox != v.Address || msg.ID != id || msg.Labels == nil || msg.Subject != in.Subject {
		return
	}
	from, err := mail.ParseAddress(msg.From)
	if err != nil || !strings.EqualFold(from.Address, in.From) {
		return
	}
	body := msg.Text
	if !plain {
		body, err = decodeMailText(strings.NewReader(msg.HTML), "text/html", "utf-8", v.Secret, false, true)
		if err != nil {
			return
		}
	}
	normalize := func(s string) string {
		return strings.TrimRight(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
	}
	if normalize(body) == "" || normalize(body) != normalize(in.Body) {
		return
	}
	in.Labels, in.Authentication = msg.Labels, msg.Auth
}
