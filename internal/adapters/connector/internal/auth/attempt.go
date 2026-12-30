package auth

import (
	"context"
	"errors"
	"time"

	cc "github.com/dearsprout/sprout/internal/capabilities/connector"
)

type Attempt struct {
	cc.SignIn
	State       string
	Cancel      context.CancelFunc
	Ready, Done chan struct{}
	Err         error
}

func NewAttempt(parent context.Context, ttl time.Duration) (context.Context, *Attempt) {
	expiry := time.Now().Add(ttl)
	ctx, cancel := context.WithDeadline(parent, expiry)
	return ctx, &Attempt{SignIn: cc.SignIn{ID: NewID(), ExpiresAt: expiry}, State: "pending", Cancel: cancel, Ready: make(chan struct{}, 1), Done: make(chan struct{})}
}
func (s *Attempt) Wait(ctx context.Context) error {
	timer := time.NewTimer(22 * time.Second)
	defer timer.Stop()
	select {
	case <-ctx.Done():
	case <-timer.C:
	case <-s.Done:
		return nil
	case <-s.Ready:
		return nil
	}
	s.Cancel()
	return cc.ErrProviderUnreachable
}

func (s *Attempt) Status(key string) (cc.SignInStatus, error) {
	if s == nil || s.ID != key || !time.Now().Before(s.ExpiresAt) {
		return cc.SignInStatus{State: "expired"}, nil
	}
	if s.Err != nil && errors.Is(s.Err, cc.ErrCredentialRejected) {
		return cc.SignInStatus{}, s.Err
	}
	return cc.SignInStatus{State: s.State}, nil
}
