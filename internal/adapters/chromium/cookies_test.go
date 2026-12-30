package chromium

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	browsercontract "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
)

func TestClearCookiesRemovesOnlyOwnedInactiveProfiles(t *testing.T) {
	parent := t.TempDir()
	path := filepath.Join(parent, "profiles")
	launcher := New(Config{ProfileDir: path})
	profile, err := createProfile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"Default/Network/Cookies", "Default/Local Storage/site", "Default/IndexedDB/site"} {
		file := filepath.Join(profile, name)
		if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte("fixture"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	untouched := filepath.Join(path, "unowned")
	if err := os.WriteFile(untouched, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	launcher.profileMu.RLock()
	if err := launcher.ClearCookies(t.Context()); !errors.Is(err, browsercontract.ErrBusy) {
		t.Fatalf("concurrent launch: %v", err)
	}
	launcher.profileMu.RUnlock()
	for range 2 {
		if err := launcher.ClearCookies(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(profile); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("profile still exists: %v", err)
	}
	if _, err := os.Stat(untouched); err != nil {
		t.Fatal(err)
	}
}
