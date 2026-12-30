package mailbox

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"time"

	cc "github.com/dearsprout/sprout/internal/capabilities/connector"
	mb "github.com/dearsprout/sprout/internal/features/mailbox/contract"
	"github.com/dearsprout/sprout/internal/shared/record"
)

var username = regexp.MustCompile(`^[a-z0-9._-]{1,64}$`)
var otp = regexp.MustCompile(`^[0-9]{6}$`)

func (s *Service) Signup(ctx context.Context, in mb.MailboxSignup) (mb.MailboxState, error) {
	s.op.Lock()
	defer s.op.Unlock()
	existing, err := s.store.Account(ctx)
	if err != nil {
		return mb.MailboxState{}, err
	}
	if existing.Key != "" {
		return mb.MailboxState{}, record.ErrConflict
	}
	name := strings.ToLower(strings.TrimSpace(in.Username))
	address := name + "@agentmail.to"
	human := strings.ToLower(strings.TrimSpace(in.HumanEmail))
	if !username.MatchString(name) || !cc.MailAddress(address).Valid() || !cc.MailAddress(human).Valid() || human == address {
		return mb.MailboxState{}, mb.ErrSignupInput
	}
	if _, err = s.store.EnsurePrimarySession(ctx); err != nil {
		return mb.MailboxState{}, err
	}
	// Reserve the credential reference before any network I/O. A crash
	// cannot orphan the one-time key or implicitly repeat registration.
	a := mb.Account{
		MailboxSettings: mb.MailboxSettings{Provider: mb.AgentMail, Address: address, SendApproval: "always", OwnerAddresses: []string{}},
		HumanEmail:      human, Key: record.NewID(), Version: record.NewID(), State: mb.PendingVerification,
		// The existing schema requires positive values. Neither is used
		// until the first authenticated EXAMINE replaces both.
		Cursor: mb.Cursor{Validity: 1, Next: 1},
	}
	if err = s.store.Configure(ctx, "", a); err != nil {
		return mb.MailboxState{}, err
	}
	if err = s.driver.Signup(ctx, a); err != nil {
		if !errors.Is(err, mb.ErrSignupUnknown) {
			finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			if e := s.clear(finish); e != nil {
				return mb.MailboxState{}, e
			}
		}
		return mb.MailboxState{}, err
	}
	return s.state(a), nil
}

func (s *Service) pending(ctx context.Context) (mb.Account, error) {
	a, err := s.store.Account(ctx)
	if err != nil {
		return a, err
	}
	if a.Provider != mb.AgentMail || a.State != mb.PendingVerification || a.HumanEmail == "" {
		return a, record.ErrConflict
	}
	return a, nil
}

func (s *Service) VerifySignup(ctx context.Context, in mb.MailboxVerify) (mb.MailboxState, error) {
	s.op.Lock()
	defer s.op.Unlock()
	a, err := s.pending(ctx)
	if err != nil {
		return mb.MailboxState{}, err
	}
	if !otp.MatchString(in.Code) {
		return mb.MailboxState{}, mb.ErrOTPFormat
	}
	if err = s.driver.VerifySignup(ctx, a, in.Code); err != nil {
		return mb.MailboxState{}, err
	}
	// Commit verification before opening either mail connection. A failed
	// login or a disconnected app must not require consuming another OTP.
	finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	old := a
	a.OwnerAddresses = []string{a.HumanEmail}
	a.HumanEmail, a.State = "", "connecting"
	return s.save(finish, old, a)
}

func (s *Service) ResendSignup(ctx context.Context) (mb.MailboxState, error) {
	s.op.Lock()
	defer s.op.Unlock()
	a, err := s.pending(ctx)
	if err != nil {
		return mb.MailboxState{}, err
	}
	if err = s.driver.ResendSignup(ctx, a); err != nil {
		return mb.MailboxState{}, err
	}
	return s.state(a), nil
}

func (s *Service) CancelSignup(ctx context.Context) error {
	s.op.Lock()
	defer s.op.Unlock()
	if _, err := s.pending(ctx); err != nil {
		return err
	}
	return s.clear(ctx)
}
