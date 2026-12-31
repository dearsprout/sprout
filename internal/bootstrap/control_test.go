package bootstrap

import (
	"context"
	"errors"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/bootstrap/service"
	"github.com/dearsprout/sprout/internal/bootstrap/settings"
	"github.com/dearsprout/sprout/internal/transport/cli/control"
)

func TestControlLifecycle(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "sprout-control-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)

	if _, err := service.Probe(t.Context(), dir); !errors.Is(err, control.ErrStopped) {
		t.Fatalf("initial status: %v", err)
	}
	unlock, err := service.Lock(dir, service.DaemonLock)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	if other, err := service.Lock(dir, service.DaemonLock); !errors.Is(err, service.ErrBusy) {
		if other != nil {
			other()
		}
		t.Fatalf("a second lock was permitted: %v", err)
	}

	l, err := service.ListenControl(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	ctx, signal := context.WithCancel(t.Context())
	defer signal()
	want := control.Status{Name: "sprout", PID: os.Getpid(), URL: "http://127.0.0.1:12345", Ready: true}
	server := &http.Server{Handler: controls(want, signal, nil)}
	go func() { _ = server.Serve(l) }()
	defer server.Close()

	got, err := service.Probe(t.Context(), dir)
	if err != nil || got != want {
		t.Fatalf("status %+v (%v), want %+v", got, err, want)
	}
	if err := service.Request(t.Context(), dir, http.MethodPost, "/stop", nil); err != nil {
		t.Fatal(err)
	}
	select {
	case <-ctx.Done():
	case <-time.After(time.Second):
		t.Fatal("stop did not notify the daemon")
	}
}

func TestConfigDoesNotBorrowProviderCredentials(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "unrelated-key")
	t.Setenv("OPENAI_BASE_URL", "https://example.org/v1")
	cfg, err := settings.Load(t.TempDir(), "", nil)
	if err != nil || cfg.Model.APIKey != "" || len(cfg.TextProviders) != 0 {
		t.Fatal("implicit model configuration", err)
	}
}

func TestConfigListenAddress(t *testing.T) {
	t.Setenv("SPROUT_HOME", t.TempDir())
	for _, tc := range []struct {
		address    string
		valid      bool
		directAuth bool
	}{
		{"127.0.0.1:8780", true, false},
		{"192.168.1.6:8780", true, true},
		{"30.12.34.56:8780", true, true},
		{"[fd00::1234]:8780", true, true},
		{"0.0.0.0:8780", true, true},
		{"[::]:8780", true, true},
		{"203.0.113.1:8780", true, true},
		{"169.254.1.2:8780", false, false},
		{"224.0.0.1:8780", false, false},
		{"[fe80::1]:8780", false, false},
		{"example.com:8780", false, false},
	} {
		t.Setenv("SPROUT_LISTEN", tc.address)
		cfg, err := settings.Load("", "", nil)
		if (err == nil) != tc.valid || (tc.valid && cfg.Listen != tc.address) {
			t.Errorf("listen %q: got %q, %v (valid=%t)", tc.address, cfg.Listen, err, tc.valid)
			continue
		}
		if tc.valid && cfg.DirectAuthEnabled() != tc.directAuth {
			t.Errorf("listen %q: DirectAuthEnabled = %t, want %t", tc.address, cfg.DirectAuthEnabled(), tc.directAuth)
		}
	}
}
