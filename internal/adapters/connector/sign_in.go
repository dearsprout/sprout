package connector

import (
	"context"
	"errors"
	"os"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/connector/internal/auth"
	"github.com/dearsprout/sprout/internal/adapters/connector/services"
	cc "github.com/dearsprout/sprout/internal/capabilities/connector"
)

func (p *provider) cancelSignInLocked() {
	if p.signIn != nil {
		p.signIn.Cancel()
		p.signIn = nil
	}
}
func (p *provider) rejectMusicLocked() error {
	p.cancelSignInLocked()
	if e := os.Remove(string(p.File)); e != nil && !errors.Is(e, os.ErrNotExist) {
		return cc.ErrUnavailable
	}
	return cc.ErrConnect
}
func (c *Catalog) CancelSignIn(_ context.Context, id, key string) (cc.SignInStatus, error) {
	if key == "" {
		return cc.SignInStatus{}, cc.ErrNotFound
	}
	if r := c.cliFor(id); r != nil {
		return r.CancelSignIn(key)
	} else if p := c.provider(id); p != nil && p.service.Music != nil {
		p.Mu.Lock()
		if p.signIn != nil && p.signIn.ID == key && p.signIn.State != "connected" {
			p.cancelSignInLocked()
		}
		p.Mu.Unlock()
	} else {
		return cc.SignInStatus{}, cc.ErrNotFound
	}
	return c.SignInStatus(context.Background(), id, key)
}

func (c *Catalog) StartSignIn(ctx context.Context, id string) (cc.SignIn, error) {
	if r := c.cliFor(id); r != nil {
		return r.StartSignIn(ctx)
	}
	p := c.provider(id)
	if p == nil || p.service.Music == nil {
		return cc.SignIn{}, cc.ErrNotFound
	}
	p.Mu.Lock()
	v, err := p.File.Load()
	if err != nil || v.Secret == "" {
		p.Mu.Unlock()
		return cc.SignIn{}, cc.ErrCredentialRejected
	}
	p.cancelSignInLocked()
	v.Session = nil
	login, s := auth.NewAttempt(context.WithoutCancel(ctx), 3*time.Minute)
	p.signIn = s
	p.Mu.Unlock()
	go func() {
		defer s.Cancel()
		defer close(s.Done)
		_, e := p.service.Music.Run(login, &v, []string{"login"}, func(state, link string) {
			p.Mu.Lock()
			defer p.Mu.Unlock()
			if p.signIn != s || login.Err() != nil {
				return
			}
			if state == "pending" && s.URL == "" && services.ValidSignInURL(link, v) {
				s.URL = link
				s.Ready <- struct{}{}
			}
			if state == "scanned" && s.URL != "" {
				s.State = "scanned"
			}
		})
		p.Mu.Lock()
		defer p.Mu.Unlock()
		if p.signIn != s {
			return
		}
		s.State = "expired"
		if login.Err() != nil || !time.Now().Before(s.ExpiresAt) {
			return
		}
		if errors.Is(e, cc.ErrCredentialRejected) {
			s.Err = auth.Rejected("开通资料已失效，请重新填写应用 ID 和私钥")
			_ = p.rejectMusicLocked()
			p.signIn = s
			return
		}
		if errors.Is(e, cc.ErrMusicRuntime) {
			s.Err = cc.ErrMusicRuntime
			return
		}
		if e != nil || len(v.Session) == 0 || s.URL == "" {
			s.Err = cc.ErrProviderUnreachable
			return
		}
		v.Revision = auth.NewID()
		v.NeedsReauth = false
		if p.File.Save(v) != nil {
			s.Err = cc.ErrUnavailable
			return
		}
		s.State = "connected"
	}()
	if err := s.Wait(ctx); err != nil {
		return cc.SignIn{}, err
	}
	p.Mu.Lock()
	defer p.Mu.Unlock()
	if s.Err != nil {
		return cc.SignIn{}, s.Err
	}
	if p.signIn != s || s.URL == "" {
		return cc.SignIn{}, cc.ErrProviderUnreachable
	}
	return s.SignIn, nil
}
func (c *Catalog) SignInStatus(_ context.Context, id, key string) (cc.SignInStatus, error) {
	if r := c.cliFor(id); r != nil {
		return r.SignInStatus(key)
	}
	p := c.provider(id)
	if p == nil || p.service.Music == nil {
		return cc.SignInStatus{}, cc.ErrNotFound
	}
	p.Mu.Lock()
	defer p.Mu.Unlock()
	return p.signIn.Status(key)
}
