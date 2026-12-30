package mailbox

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	cc "github.com/dearsprout/sprout/internal/capabilities/connector"
	identity "github.com/dearsprout/sprout/internal/features/identity/contract"
	mb "github.com/dearsprout/sprout/internal/features/mailbox/contract"
	"github.com/dearsprout/sprout/internal/shared/network"
	"github.com/dearsprout/sprout/internal/shared/record"
)

type Service struct {
	AssistantName func() string
	store         mb.Store
	driver        mb.Driver
	review        func(context.Context, string, string) error
	// Serialize binding changes with one-shot SMTP consumption and dispatch.
	op       sync.Mutex
	listener sync.Mutex
	cancel   context.CancelFunc
	changed  chan struct{}
}

func New(store mb.Store, driver mb.Driver, review func(context.Context, string, string) error) *Service {
	return &Service{store: store, driver: driver, review: review, changed: make(chan struct{}, 1)}
}
func (s *Service) Status(ctx context.Context) (mb.MailboxState, error) {
	a, err := s.store.Account(ctx)
	if err == nil && a.State == mb.PendingVerification && !s.driver.HasSignup(a) {
		// A reservation is visible before the registration request returns.
		// Wait for that request before reporting an uncertain result.
		s.op.Lock()
		defer s.op.Unlock()
		a, err = s.store.Account(ctx)
	}
	if err != nil {
		return mb.MailboxState{}, err
	}
	return s.state(a), nil
}

func (s *Service) senderName(a mb.Account) string {
	if a.SenderName != "" {
		return a.SenderName
	}
	if s.AssistantName != nil {
		if name, err := mb.NormalizeSenderName(s.AssistantName()); err == nil && name != "" {
			return name
		}
	}
	return identity.DefaultName
}

func (s *Service) state(a mb.Account) mb.MailboxState {
	out := mb.MailboxState{MailboxSettings: a.MailboxSettings, State: a.State, Delivery: a.Delivery, LastSyncedAt: a.LastSyncedAt, ErrorCode: a.ErrorCode, Providers: s.driver.Providers(), SenderVerification: supportsVerification(a.Provider)}
	out.SenderName = s.senderName(a)
	for i, p := range out.Providers {
		out.Providers[i].SenderVerification = supportsVerification(p.ID)
	}
	out.SendApproval = "always"
	if out.OwnerAddresses == nil {
		out.OwnerAddresses = []string{}
	}
	if a.Key == "" {
		out.State = "unbound"
	} else if !out.SenderVerification {
		out.VerificationNote = "此邮箱暂时无法验证本人身份。所有来信仅供查看。"
	}
	out.Description = map[string]string{"unbound": "尚未绑定助理邮箱", "connected": "已连接", "connecting": "正在连接邮箱", "paused": "已暂停收信", "error": "连接中断，正在重试"}[out.State]
	if out.ErrorCode == "auth_failed" {
		out.Description = "邮箱拒绝登录，请更新授权码后再试"
		if a.Provider == mb.AgentMail {
			out.Description = "AgentMail 拒绝登录，请检查邮箱是否仍可用"
		}
	}
	if a.State == mb.PendingVerification {
		out.HumanEmail = a.HumanEmail
		out.Description = "请填写本人邮箱收到的 6 位验证码"
		if !s.driver.HasSignup(a) {
			out.ErrorCode, out.Description = "signup_unknown", mb.ErrSignupUnknown.Error()
		}
	}
	return out
}
func owners(address string, values []string) ([]string, error) {
	if len(values) > 50 {
		return nil, mb.ErrConfig
	}
	out := []string{}
	for _, v := range values {
		v = strings.ToLower(strings.TrimSpace(v))
		if !cc.MailAddress(v).Valid() || v == address {
			return nil, mb.ErrConfig
		}
		if !slices.Contains(out, v) {
			out = append(out, v)
		}
	}
	return out, nil
}
func validServer(s *mb.MailboxServer) bool {
	return s != nil && network.ValidHost(s.Host) && s.Port >= 1 && s.Port <= 65535 && (s.Encryption == "tls" || s.Encryption == "starttls")
}
func validCode(code string) bool {
	return strings.TrimSpace(code) != "" && len(code) <= 4096 && !strings.ContainsAny(code, "\r\n\x00")
}
func (s *Service) Bind(ctx context.Context, in mb.MailboxBind) (mb.MailboxState, error) {
	s.op.Lock()
	defer s.op.Unlock()
	existing, err := s.store.Account(ctx)
	if err != nil {
		return mb.MailboxState{}, err
	}
	if existing.Key != "" {
		return mb.MailboxState{}, record.ErrConflict
	}
	in.Address = strings.ToLower(strings.TrimSpace(in.Address))
	if !cc.MailAddress(in.Address).Valid() || !validCode(in.AuthorizationCode) || in.SendApproval != "" && in.SendApproval != "always" {
		return mb.MailboxState{}, mb.ErrConfig
	}
	if _, ok := receivers[in.Provider]; !ok {
		return mb.MailboxState{}, mb.ErrConfig
	}
	if in.Provider == "custom" {
		if !validServer(in.IMAP) || !validServer(in.SMTP) {
			return mb.MailboxState{}, mb.ErrConfig
		}
	} else if in.IMAP != nil || in.SMTP != nil {
		return mb.MailboxState{}, mb.ErrConfig
	}
	in.OwnerAddresses, err = owners(in.Address, in.OwnerAddresses)
	if err != nil {
		return mb.MailboxState{}, err
	}
	in.SendApproval = "always"
	a := mb.Account{MailboxSettings: in.MailboxSettings, Key: record.NewID(), State: "connecting"}
	a.SenderName, err = mb.NormalizeSenderName(in.SenderName)
	if err != nil {
		return mb.MailboxState{}, err
	}
	a.Cursor, err = s.driver.Verify(ctx, a, in.AuthorizationCode)
	if err != nil {
		return mb.MailboxState{}, err
	}
	if _, err = s.store.EnsurePrimarySession(ctx); err != nil {
		_ = s.driver.ForgetExcept("")
		return mb.MailboxState{}, err
	}
	return s.save(ctx, existing, a)
}
func (s *Service) save(ctx context.Context, old, a mb.Account) (mb.MailboxState, error) {
	a.Version = record.NewID()
	if err := s.store.Configure(ctx, old.Version, a); err != nil {
		_ = s.driver.ForgetExcept(old.Key)
		return mb.MailboxState{}, err
	}
	s.reload()
	if err := s.driver.ForgetExcept(a.Key); err != nil {
		return mb.MailboxState{}, err
	}
	return s.Status(ctx)
}
func (s *Service) Update(ctx context.Context, in mb.MailboxPatch) (mb.MailboxState, error) {
	s.op.Lock()
	defer s.op.Unlock()
	a, err := s.store.Account(ctx)
	if err != nil {
		return mb.MailboxState{}, err
	}
	if a.Key == "" {
		return mb.MailboxState{}, record.ErrNotFound
	}
	if a.State == mb.PendingVerification {
		return mb.MailboxState{}, record.ErrConflict
	}
	if a.Provider == mb.AgentMail && in.AuthorizationCode != nil {
		return mb.MailboxState{}, mb.ErrConfig
	}
	if in.SendApproval != nil && *in.SendApproval != "always" || in == (mb.MailboxPatch{}) {
		return mb.MailboxState{}, mb.ErrConfig
	}
	old := a
	if in.OwnerAddresses != nil {
		a.OwnerAddresses, err = owners(a.Address, *in.OwnerAddresses)
		if err != nil {
			return mb.MailboxState{}, err
		}
	}
	if in.SenderName != nil {
		a.SenderName, err = mb.NormalizeSenderName(*in.SenderName)
		if err != nil {
			return mb.MailboxState{}, err
		}
		// A display name affects only future SMTP headers. Leave the running
		// listener's version, progress and any pending approval untouched.
		samePause := in.Paused == nil || *in.Paused == (a.State == "paused")
		if in.AuthorizationCode == nil && samePause && slices.Equal(a.OwnerAddresses, old.OwnerAddresses) {
			if a.SenderName == old.SenderName {
				return s.state(a), nil
			}
			if err = s.store.SetSenderName(ctx, a.Version, a.SenderName); err != nil {
				return mb.MailboxState{}, err
			}
			return s.Status(ctx)
		}
	}
	if in.AuthorizationCode != nil {
		if !validCode(*in.AuthorizationCode) {
			return mb.MailboxState{}, mb.ErrConfig
		}
		a.Key = record.NewID()
		if _, err = s.driver.Verify(ctx, a, *in.AuthorizationCode); err != nil {
			return mb.MailboxState{}, err
		}
		a.ErrorCode = ""
		if a.State != "paused" {
			a.State = "connecting"
		}
	}
	if in.Paused != nil {
		if *in.Paused {
			a.State = "paused"
		} else if a.ErrorCode == "auth_failed" {
			a.State = "error"
		} else {
			a.State = "connecting"
		}
	}
	return s.save(ctx, old, a)
}
func (s *Service) Unbind(ctx context.Context) error {
	s.op.Lock()
	defer s.op.Unlock()
	return s.clear(ctx)
}
func (s *Service) clear(ctx context.Context) error {
	if err := s.store.ClearMailbox(ctx); err != nil {
		return err
	}
	s.reload()
	return s.driver.ForgetExcept("")
}
func (s *Service) Threads(ctx context.Context, cursor string, limit int) (mb.MailboxPage, error) {
	return s.store.Threads(ctx, cursor, limit)
}
func (s *Service) Thread(ctx context.Context, id string) (mb.MailboxThread, error) {
	return s.store.Thread(ctx, id)
}
func (s *Service) Retry(ctx context.Context, thread, id string) error {
	return s.store.Retry(ctx, thread, id)
}
func (s *Service) Decide(ctx context.Context, thread, id string, in mb.MailboxDecision) error {
	if in.Revision == "" || in.Decision != "allow_once" && in.Decision != "deny" {
		return record.ErrInvalid
	}
	s.op.Lock()
	defer s.op.Unlock()
	a, err := s.store.Account(ctx)
	if err != nil {
		return err
	}
	reply, err := s.store.Consume(ctx, thread, id, in, a, time.Now().UTC())
	if err != nil || in.Decision == "deny" {
		return err
	}
	// Consume is durable before the first network byte. Never re-enter SMTP
	// after cancellation, a crash or an ambiguous final DATA response.
	sender := a
	sender.SenderName = s.senderName(a)
	err = s.driver.Send(ctx, sender, reply)
	status, reason := "sent", ""
	if errors.Is(err, mb.ErrUnknown) {
		status, reason = "unknown", mb.ErrUnknown.Error()
	} else if err != nil {
		status, reason = "failed", "回复发送失败，请检查邮箱设置"
	}
	finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if e := s.store.Sent(finish, id, status, reason); e != nil {
		return mb.ErrUnknown
	}
	if errors.Is(err, mb.ErrLogin) {
		updated := a
		updated.State, updated.ErrorCode = "error", "auth_failed"
		if a.State == "paused" {
			updated.State = "paused"
		}
		if _, e := s.save(finish, a, updated); e != nil {
			return e
		}
	}
	return err
}
