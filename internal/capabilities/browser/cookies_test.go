package browser

import (
	"context"
	"errors"
	"testing"

	browsercontract "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
)

type cookieTestLauncher struct {
	originTestEngine
	entered, release chan struct{}
}

func (f *cookieTestLauncher) ClearCookies(ctx context.Context) error {
	close(f.entered)
	select {
	case <-f.release:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func TestClearCookiesAndWindowAdmissionExcludeEachOther(t *testing.T) {
	f := &cookieTestLauncher{entered: make(chan struct{}), release: make(chan struct{})}
	m := New(t.Context(), &originTestStore{}, f)
	key := windowKey{"session", "window"}
	slot, err := m.reserve(key, func() {})
	if err != nil {
		t.Fatal(err)
	}
	if m.CookieStatus().Clearable || !errors.Is(m.ClearCookies(t.Context()), browsercontract.ErrBusy) {
		t.Fatal("active window did not block clearing")
	}
	slot.mu.Unlock()
	m.release(key, slot)
	m.cleanup.Done()

	done := make(chan error, 1)
	go func() { done <- m.ClearCookies(t.Context()) }()
	select {
	case <-f.entered:
	case <-t.Context().Done():
		t.Fatal("clearing did not start")
	}
	_, err = m.reserve(key, func() {})
	close(f.release)
	if !errors.Is(err, browsercontract.ErrBusy) {
		t.Fatalf("window opened during clearing: %v", err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if !m.CookieStatus().Clearable {
		t.Fatal("clearing did not restore availability")
	}
}
