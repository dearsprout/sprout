package chromium

import (
	"archive/zip"
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
)

type installTransport func(*http.Request) (*http.Response, error)

func (f installTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestBrowserInstallDigestAndDuplicate(t *testing.T) {
	home := t.TempDir()
	d := release("linux/amd64")
	d.size = 4
	var calls atomic.Int32
	gate := make(chan struct{})
	rt := installTransport(func(r *http.Request) (*http.Response, error) {
		calls.Add(1)
		if r.URL.String() != d.url() {
			t.Error(r.URL.Host)
		}
		select {
		case <-gate:
		case <-r.Context().Done():
			return nil, r.Context().Err()
		}
		return &http.Response{StatusCode: 200, ContentLength: 4, Body: io.NopCloser(strings.NewReader("fake"))}, nil
	})
	l := managed(t.Context(), home, Config{ProfileDir: filepath.Join(home, "profiles")}, rt, d, "")
	if l.Available() || l.BrowserItem().State != "missing" {
		t.Fatal(l.BrowserItem())
	}
	for range 2 {
		if l.InstallBrowser(t.Context()).State != "installing" {
			t.Fatal(l.BrowserItem())
		}
	}
	close(gate)
	l.WaitInstall()
	v := l.BrowserItem()
	if l.Available() || calls.Load() != 1 || v.State != "failed" || v.Downloaded != 4 || v.Reason != errDigest.Error() {
		t.Fatal(v, calls.Load())
	}
	if files, err := os.ReadDir(l.install.dir); err != nil || len(files) != 0 {
		t.Fatal(files, err)
	}
}

func TestBrowserInstallSystemFailure(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip()
	}
	home := t.TempDir()
	script := filepath.Join(home, "chromium")
	if err := os.WriteFile(script, []byte("#!/bin/sh\ncase \"$*\" in *--no-sandbox*) exit 99;; esac\necho 'No usable sandbox! /private/fixture' >&2\nexit 1\n"), 0700); err != nil {
		t.Fatal(err)
	}
	rt := installTransport(func(*http.Request) (*http.Response, error) { panic("unexpected download") })
	l := managed(t.Context(), home, Config{ProfileDir: filepath.Join(home, "profiles")}, rt, release("linux/amd64"), script)
	if !l.Available() || l.BrowserItem().State != "installed" || l.BrowserItem().Bytes != 0 {
		t.Fatal(l.BrowserItem())
	}
	l.InstallBrowser(t.Context())
	l.WaitInstall()
	if v := l.BrowserItem(); l.Available() || v.State != "failed" || !strings.Contains(v.Reason, "沙箱") || strings.Contains(v.Reason, "fixture") {
		t.Fatal(v)
	}
}

func TestChromeArchivePaths(t *testing.T) {
	d := release("linux/amd64")
	for name, target := range map[string]string{"../escape": "", "chrome-linux64/../escape": "", "elsewhere": "", "chrome-linux64/link": "../../escape", "chrome-linux64/alias": "/private/file", "chrome-linux64/inside": "chrome"} {
		var buf bytes.Buffer
		z := zip.NewWriter(&buf)
		for n, content := range map[string]string{"chrome-linux64/chrome": "ok", name: target} {
			h := &zip.FileHeader{Name: n}
			if content == target && target != "" {
				h.SetMode(os.ModeSymlink | 0777)
			} else {
				h.SetMode(0755)
			}
			f, err := z.CreateHeader(h)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = f.Write([]byte(content)); err != nil {
				t.Fatal(err)
			}
		}
		if err := z.Close(); err != nil {
			t.Fatal(err)
		}
		zr, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
		if err != nil {
			t.Fatal(err)
		}
		root, err := os.OpenRoot(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		err = d.extract(t.Context(), root, zr)
		root.Close()
		if (err == nil) != (target == "chrome") {
			t.Fatalf("%s: %v", name, err)
		}
	}
}

// Opt-in fixtures are the unmodified official archives, verified by the
// production downloader. Never use the host's profile or a remote website.
func TestBrowserOfficialPackages(t *testing.T) {
	dir := os.Getenv("SPROUT_TEST_CHROME_PACKAGES")
	if dir == "" {
		t.Skip("requires public release fixtures")
	}
	for _, target := range []string{"darwin/arm64", "linux/amd64"} {
		d := release(target)
		t.Run(d.platform, func(t *testing.T) {
			home := t.TempDir()
			cfg := Config{ProfileDir: filepath.Join(home, "profiles")}
			rt := installTransport(func(r *http.Request) (*http.Response, error) {
				if r.URL.String() != d.url() {
					return nil, fmt.Errorf("unexpected URL")
				}
				f, err := os.Open(filepath.Join(dir, d.platform+".zip"))
				if err != nil {
					return nil, err
				}
				return &http.Response{StatusCode: 200, ContentLength: d.size, Body: f}, nil
			})
			if target != runtime.GOOS+"/"+runtime.GOARCH {
				root, err := os.OpenRoot(home)
				if err != nil {
					t.Fatal(err)
				}
				defer root.Close()
				if err := d.download(t.Context(), rt, root, new(atomic.Int64)); err != nil {
					t.Fatal(err)
				}
				return
			}
			l := managed(t.Context(), home, cfg, rt, d, "")
			if l.InstallBrowser(t.Context()).State != "installing" {
				t.Fatal(l.BrowserItem())
			}
			l.WaitInstall()
			item := l.BrowserItem()
			if item.State != "installed" || item.Downloaded != d.size || item.Version != chromeVersion {
				t.Fatal(item)
			}
			t.Log(item)
			for _, launcher := range []*Launcher{l, managed(t.Context(), home, cfg, nil, d, "")} {
				if !launcher.Available() {
					t.Fatal("not activated")
				}
				ctx, cancel := context.WithCancel(t.Context())
				engine, err := launcher.Launch(ctx)
				if err != nil {
					cancel()
					t.Fatal(err)
				}
				engine.Close()
				cancel()
			}
			if system, err := ResolveExecutable(""); err == nil {
				other := t.TempDir()
				systemApp := NewManaged(t.Context(), other, Config{ProfileDir: filepath.Join(other, "profiles")}, nil)
				if systemApp.install.system != system || !systemApp.Available() {
					t.Fatal("detected system browser not auto-enabled")
				}
				systemApp.InstallBrowser(t.Context())
				systemApp.WaitInstall()
				if !systemApp.Available() || systemApp.BrowserItem().Bytes != 0 {
					t.Fatal(systemApp.BrowserItem())
				}
				t.Log(systemApp.BrowserItem())
			}
		})
	}
}

func TestManagedBrowserLiveSettings(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, "browser-runtime")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "enabled"), []byte("system"), 0600); err != nil {
		t.Fatal(err)
	}
	cfg := Config{Executable: "disabled", ProfileDir: filepath.Join(home, "profiles")}
	launcher := managed(t.Context(), home, cfg, nil, distribution{}, "/fixture/browser")
	if launcher.Available() || launcher.InstallBrowser(t.Context()).State != "disabled" {
		t.Fatal("installation overrode pause")
	}
	launcher.ApplySettings("auto", "Example/1")
	if !launcher.Available() || launcher.config.UserAgent != "Example/1" {
		t.Fatal("not live")
	}
	launcher.ApplySettings("disabled", "Example/2")
	if launcher.Available() {
		t.Fatal("explicit pause ignored")
	}
	launcher.ApplySettings("", "")
	if !launcher.Available() {
		t.Fatal("reset lost previous choice")
	}
}
