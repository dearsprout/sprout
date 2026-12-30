package browser

import (
	"context"

	browsercontract "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
)

type cookieStore interface {
	ClearCookies(context.Context) error
}

type CookieStatus struct {
	Clearable bool   `json:"clearable"`
	Reason    string `json:"reason,omitempty"`
}

func (m *Manager) CookieStatus() CookieStatus {
	if m == nil || !m.Available() {
		return CookieStatus{Reason: "browser_unavailable"}
	}
	if _, ok := m.launcher.(cookieStore); !ok || m.ctx.Err() != nil {
		return CookieStatus{Reason: "browser_unavailable"}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.live) != 0 || m.clearingCookies {
		return CookieStatus{Reason: "browser_active"}
	}
	return CookieStatus{Clearable: true}
}

func (m *Manager) ClearCookies(ctx context.Context) error {
	if m == nil || !m.Available() {
		return browsercontract.ErrUnavailable
	}
	store, ok := m.launcher.(cookieStore)
	if !ok || m.ctx.Err() != nil {
		return browsercontract.ErrUnavailable
	}
	m.mu.Lock()
	if len(m.live) != 0 || m.clearingCookies {
		m.mu.Unlock()
		return browsercontract.ErrBusy
	}
	m.clearingCookies = true
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		m.clearingCookies = false
		m.mu.Unlock()
	}()
	return store.ClearCookies(ctx)
}
