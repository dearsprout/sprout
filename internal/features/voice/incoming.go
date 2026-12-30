package voice

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/dearsprout/sprout/internal/features/notifications"
	notificationsdata "github.com/dearsprout/sprout/internal/features/notifications/contract"
	contract "github.com/dearsprout/sprout/internal/features/voice/contract"
	work "github.com/dearsprout/sprout/internal/features/work/contract"
	record "github.com/dearsprout/sprout/internal/shared/record"
)

type IncomingStore interface {
	OfferIncoming(context.Context, work.Work, string, contract.Opening, string) (contract.Incoming, bool, error)
	Incoming(context.Context, string) (contract.Incoming, error)
	SettleIncoming(context.Context, string, string, string) (contract.Incoming, error)
	CheckVoiceSession(context.Context, string) error
	VoIPTargets(context.Context) ([]notificationsdata.Phone, error)
	InvalidateVoIP(context.Context, notificationsdata.Phone) error
}

type Admission interface {
	Capabilities() contract.Capabilities
	Busy() bool
	Start(context.Context, string, contract.StartRequest) (contract.StartResult, bool, error)
	End(string, string) (contract.Call, error)
}

// The gate serializes short local admissions with outgoing dials. It is never
// held during APNs delivery, ringing or media. SQLite owns the durable winner.
type IncomingCalls struct {
	Store     IncomingStore
	Calls     Admission
	Push      notifications.Provider
	listeners atomic.Int64
	gate      sync.Mutex
	ringing   string
}

// Listen registers one foreground client for the lifetime of its activity stream.
func (s *IncomingCalls) Listen() func() {
	s.listeners.Add(1)
	return sync.OnceFunc(func() { s.listeners.Add(-1) })
}

func (s *IncomingCalls) Dial(ctx context.Context, session string, in contract.StartRequest) (contract.StartResult, bool, error) {
	s.gate.Lock()
	defer s.gate.Unlock()
	out, created, err := s.Calls.Start(ctx, session, in)
	if created && s.ringing != "" {
		_, _ = s.Store.SettleIncoming(ctx, s.ringing, contract.Missed, "")
	}
	return out, created, err
}

func (s *IncomingCalls) Lookup(ctx context.Context, id string) (contract.Incoming, error) {
	c, err := s.Store.Incoming(ctx, id)
	if err != nil {
		return c, err
	}
	if c.Status == contract.Ringing && !time.Now().Before(c.ExpiresAt) {
		c, err = s.Store.SettleIncoming(ctx, id, contract.Missed, "")
		if errors.Is(err, contract.ErrConflict) {
			return s.Store.Incoming(ctx, id)
		}
	}
	return c, err
}

func (s *IncomingCalls) Decline(ctx context.Context, id string) (contract.Incoming, error) {
	c, err := s.Store.SettleIncoming(ctx, id, contract.Declined, "")
	if err == nil && c.Status != contract.Declined {
		err = contract.ErrConflict
	}
	return c, err
}

func (s *IncomingCalls) Answer(ctx context.Context, id, installation string) (contract.StartResult, error) {
	s.gate.Lock()
	defer s.gate.Unlock()
	var empty contract.StartResult
	c, err := s.Lookup(ctx, id)
	if err != nil {
		return empty, err
	}
	if c.Status != contract.Ringing {
		return empty, contract.ErrConflict
	}
	if err = s.Store.CheckVoiceSession(ctx, c.SessionID); err != nil {
		_, _ = s.Store.SettleIncoming(ctx, id, contract.Cancelled, "")
		return empty, err
	}
	out, created, err := s.Calls.Start(ctx, c.SessionID, contract.StartRequest{ID: record.NewID(), InstallationID: installation, Incoming: &c})
	if err != nil || !created {
		status := contract.Unreachable
		if err == nil || errors.Is(err, contract.ErrConflict) {
			status, err = contract.Missed, contract.ErrConflict
		}
		_, _ = s.Store.SettleIncoming(ctx, id, status, "")
		return empty, err
	}
	winner, err := s.Store.SettleIncoming(ctx, id, contract.Answered, out.Call.ID)
	if err != nil || winner.Status != contract.Answered {
		_, _ = s.Calls.End(c.SessionID, out.Call.ID)
		if err == nil {
			err = contract.ErrConflict
		}
		return empty, err
	}
	return out, nil
}

func (s *IncomingCalls) CallUser(ctx context.Context, w work.Work, key string, opening contract.Opening) (contract.Incoming, error) {
	opening.Reason, opening.Content = strings.TrimSpace(opening.Reason), strings.TrimSpace(opening.Content)
	if key == "" || opening.Reason == "" || utf8.RuneCountInString(opening.Reason) > 80 || strings.ContainsFunc(opening.Reason, unicode.IsControl) ||
		opening.Content == "" || len(opening.Content) > 3500 || strings.ContainsRune(opening.Content, 0) {
		return contract.Incoming{}, record.ErrInvalid
	}
	var targets []notificationsdata.Phone
	var err error
	if s.Push != nil {
		targets, err = s.Store.VoIPTargets(ctx)
		if err != nil {
			return contract.Incoming{}, err
		}
	}
	s.gate.Lock()
	status := contract.Ringing
	switch {
	case s.Calls.Busy():
		status = contract.Missed
	case !s.Calls.Capabilities().Available || len(targets) == 0 && s.listeners.Load() == 0:
		status = contract.Unreachable
	}
	c, created, err := s.Store.OfferIncoming(ctx, w, key, opening, status)
	if err == nil && created && c.Status == contract.Ringing {
		s.ringing = c.ID
	}
	s.gate.Unlock()
	if err != nil || c.Status != contract.Ringing {
		return c, err
	}
	finished := false
	if created {
		defer func() {
			if !finished {
				cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
				defer cancel()
				_, _ = s.Store.SettleIncoming(cleanup, c.ID, contract.Cancelled, "")
			}
			s.gate.Lock()
			if s.ringing == c.ID {
				s.ringing = ""
			}
			s.gate.Unlock()
		}()
	}
	// Only the first execution sends. A duplicate waits on the original receipt.
	pending := 0
	accepted := false
	sent := make(chan bool, len(targets))
	delivery, stop := context.WithDeadline(ctx, c.ExpiresAt)
	defer stop()
	if created {
		pending = len(targets)
		for _, target := range targets {
			go func() { sent <- s.ringPhone(delivery, target, c) }()
		}
	}
	tick := time.NewTicker(200 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return c, ctx.Err()
		case ok := <-sent:
			pending--
			accepted = accepted || ok
			if !accepted && pending == 0 && s.listeners.Load() == 0 {
				if _, err = s.Store.SettleIncoming(ctx, c.ID, contract.Unreachable, ""); err != nil && !errors.Is(err, contract.ErrConflict) {
					return c, err
				}
			}
		case <-tick.C:
		}
		current, err := s.Lookup(ctx, c.ID)
		if err != nil || current.Status != contract.Ringing {
			finished = err == nil
			return current, err
		}
	}
}

func (s *IncomingCalls) ringPhone(ctx context.Context, p notificationsdata.Phone, c contract.Incoming) bool {
	req := notificationsdata.Request{Push: notificationsdata.VoIPPush, ID: c.ID, Token: p.Token, InstallationTag: notifications.InstallationTag(p.InstallationID), ExpiresAt: c.ExpiresAt}
	for attempt := 0; attempt < 2; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return false
			case <-time.After(350 * time.Millisecond):
			}
			if current, err := s.Lookup(ctx, c.ID); err != nil || current.Status != contract.Ringing {
				return false
			}
		}
		send, cancel := context.WithTimeout(ctx, 4*time.Second)
		result := s.Push.Send(send, req)
		cancel()
		switch result.Kind {
		case notificationsdata.Accepted:
			return true
		case notificationsdata.InvalidToken:
			if result.InvalidatedAt.IsZero() || !p.Registered.After(result.InvalidatedAt) {
				_ = s.Store.InvalidateVoIP(ctx, p)
			}
			return false
		case notificationsdata.Retry:
			if !result.RetryAt.IsZero() {
				return false
			}
		default:
			return false
		}
	}
	return false
}
