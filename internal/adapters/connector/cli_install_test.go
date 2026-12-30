//go:build darwin || linux

package connector

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dearsprout/sprout/extensions"
	"github.com/dearsprout/sprout/internal/adapters/connector/cli"
	"github.com/dearsprout/sprout/internal/adapters/connector/cli/testdata/cliarchive"
	hostexec "github.com/dearsprout/sprout/internal/adapters/exec/host"
	"github.com/dearsprout/sprout/internal/adapters/network"
	cc "github.com/dearsprout/sprout/internal/capabilities/connector"
)

func installCatalog(t *testing.T, home string, run cc.CLIRunner, transport http.RoundTripper) (*Catalog, *cli.Runtime) {
	t.Helper()
	c, _ := New()
	c, err := c.WithBuiltins(serviceStore{}, home, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	c.entries = nil // Isolate list reads from unrelated account and device services.
	// Never depend on the machine's installed CLI or its login.
	c, err = c.withCLI(t.Context(), []string{"github"}, extensions.Connectors, home, t.TempDir(), run, func(string) (string, error) { return "", os.ErrNotExist }, transport)
	if err != nil {
		t.Fatal(err)
	}
	r := c.cliFor("github")
	if r == nil {
		entry, _ := c.Get(t.Context(), "github")
		t.Fatal(entry.UnavailableReason)
	}
	return c, r
}

func TestCLIInstallOfficial(t *testing.T) {
	if os.Getenv("SPROUT_TEST_CLI_INSTALL") != "1" {
		t.Skip("opt-in download of the pinned public release")
	}
	route, err := network.New(network.Config{})
	if err != nil {
		t.Fatal(err)
	}
	c, r := installCatalog(t, t.TempDir(), hostexec.RunCLI, route.InstallTransport())
	done := make(chan struct{})
	entry, pending, err := c.Install(t.Context(), "github", func() { close(done) })
	if err != nil || !pending || entry.Installation == nil || entry.Installation.State != "installing" {
		t.Fatal(entry, err)
	}
	select {
	case <-done:
	case <-time.After(125 * time.Second):
		t.Fatal("install timeout")
	}
	entry, err = c.Get(t.Context(), "github")
	if err != nil || entry.Installation != nil || !entry.Available || entry.State != cc.Disconnected || !slices.Contains(entry.AllowedActions, "connect") {
		t.Fatalf("%+v %v %+v", entry, err, entry.Installation)
	}
	if !strings.HasPrefix(r.InstalledProgram(), r.Instance+"/private/cli/github/bin/") {
		t.Fatal("wrong destination")
	}
	t.Log("sandboxed version and disconnected status verified", r.Options.InstallSpec().Version)
}

func TestCLIInstallLifecycle(t *testing.T) {
	home := t.TempDir()
	bin := filepath.Join(home, "private/cli/github/bin")
	cliWrite(t, filepath.Join(bin, ".install-stale", "junk"), "old")
	cliWrite(t, filepath.Join(bin, "keep"), "keep")
	var downloads, versions atomic.Int32
	release := make(chan struct{})
	archive := cliarchive.Build(t, true, "bin/gh", false)
	transport := serviceRoundTrip(func(req *http.Request) (*http.Response, error) {
		if req.URL.Scheme != "https" || req.Referer() != "" || req.Header.Get("Authorization") != "" {
			t.Error("unexpected request")
		}
		if _, ok := req.Context().Deadline(); !ok {
			t.Error("no deadline")
		}
		n := downloads.Add(1)
		response := &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(archive)), Header: http.Header{}}
		switch n {
		case 1:
			response.Body = io.NopCloser(strings.NewReader("tampered"))
		case 2:
			response.StatusCode = 302
			response.Header.Set("Location", "http://example.org/fake")
		case 3:
			select {
			case <-release:
			case <-req.Context().Done():
				return nil, req.Context().Err()
			}
		default:
			t.Error("downloaded more than once")
		}
		return response, nil
	})
	var system atomic.Bool
	runner := func(ctx context.Context, p cc.CLIProcess) (int, error) {
		if slices.Equal(p.Argv, []string{"--version"}) {
			versions.Add(1)
			if got, err := os.ReadFile(p.Program); err != nil || string(got) != "sample" {
				t.Error("invalid staging", err)
			}
			fmt.Fprintln(p.Stdout, "gh version 2.108.0")
			return 0, nil
		}
		if system.Load() != (p.Program == "/usr/bin/gh") {
			t.Error("system priority", p.Program)
		}
		return 1, nil
	}
	c, r := installCatalog(t, home, runner, transport)
	programs := c.Programs()
	if len(programs) != 1 || programs[0].Installed || programs[0].Install == nil || programs[0].Install.ID != "connector:github" || programs[0].Install.Bytes <= 0 || programs[0].Install.Version != "2.108.0" {
		t.Fatal(programs)
	}

	if _, err := os.Stat(filepath.Join(bin, ".install-stale")); !os.IsNotExist(err) {
		t.Fatal("left stale stage")
	}
	if _, err := os.Stat(filepath.Join(bin, "keep")); err != nil {
		t.Fatal(err)
	}
	r.Resolve = func(string) (string, error) {
		if system.Load() {
			return "/usr/bin/gh", nil
		}
		return "", os.ErrNotExist
	}
	r.Options.InstallSpec().Platforms[runtime.GOOS+"/"+runtime.GOARCH] = cli.Archive{Size: int64(len(archive)), URL: "https://example.org/test.zip", Path: "bin/gh", SHA256: fmt.Sprintf("%x", sha256.Sum256(archive))}
	check := func(state, reason string) {
		t.Helper()
		entry, err := c.Get(t.Context(), "github")
		info := entry.Installation
		if item := c.Programs()[0].Install; item.State != state || item.Reason != reason {
			t.Fatal(item)
		}
		if err != nil || entry.Available || info == nil || info.Name != "GitHub CLI" || info.State != state || info.Error != reason || entry.UnavailableReason != "需要先安装 GitHub CLI" || slices.Contains(entry.AllowedActions, "install") != (state != "installing") {
			t.Fatalf("%+v %v %+v", entry, err, info)
		}
	}
	check("missing", "")
	done := make(chan struct{}, 8)
	notify := func() { done <- struct{}{} }
	wait := func() {
		t.Helper()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("no completion event")
		}
	}
	start := func() {
		entry, pending, err := c.Install(t.Context(), "github", notify)
		if err != nil || !pending || entry.Installation == nil || entry.Installation.State != "installing" {
			t.Error("install response", entry, err)
		}
	}
	for _, reason := range []string{"安装包校验失败", "下载失败，请稍后重试"} {
		start()
		wait()
		check("failed", reason)
		if r.InstalledProgram() != "" || versions.Load() != 0 {
			t.Fatal("unverified program published")
		}
	}
	var wg sync.WaitGroup
	for range 12 {
		wg.Go(start)
	}
	wg.Wait()
	check("installing", "")
	if _, err := c.List(t.Context()); err != nil {
		t.Fatal(err)
	}
	close(release)
	wait()
	if downloads.Load() != 3 || versions.Load() != 1 || len(done) != 0 {
		t.Fatal("overlapping installs", downloads.Load(), versions.Load())
	}
	entry, pending, err := c.Install(t.Context(), "github", notify)
	if err != nil || pending || entry.Installation != nil || !entry.Available || entry.State != cc.Disconnected || !slices.Contains(entry.AllowedActions, "connect") {
		t.Fatal(entry, err)
	}
	if _, _, err = c.Install(t.Context(), "mail", nil); !errors.Is(err, cc.ErrNotFound) {
		t.Fatal(err)
	}
	system.Store(true)
	if entry, err = c.Get(t.Context(), "github"); err != nil || !entry.Available || r.Program != "/usr/bin/gh" {
		t.Fatal("program did not refresh", err)
	}
	system.Store(false)
	if err = os.Remove(r.InstalledProgram()); err != nil {
		t.Fatal(err)
	}
	if err = os.Symlink("keep", filepath.Join(bin, "gh")); err != nil {
		t.Fatal(err)
	}
	check("missing", "")
}

func TestCLIRejectsUserInstall(t *testing.T) {
	home := t.TempDir()
	for _, name := range []string{"connector.yaml", "manifest.yaml", "CONNECTOR.md", "icon.png"} {
		b, err := extensions.Connectors.ReadFile("connectors/github/" + name)
		if err != nil {
			t.Fatal(err)
		}
		cliWrite(t, filepath.Join(home, "extensions/connectors/github", name), string(b))
	}
	f, err := cli.ReadSource(home, "github", extensions.Connectors)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err = parseCLI(f, "github"); !errors.Is(err, cli.ErrExternalInstall) {
		t.Fatal(err)
	}
	c, r := cliFixture(t, "/none", "secret", testURL, "ok")
	r.Resolve = func(string) (string, error) { return "", os.ErrNotExist }
	entry, err := c.Get(t.Context(), testID)
	if err != nil || entry.Installation != nil || entry.UnavailableReason != "没有找到 sample，请先在运行 Sprout 的电脑上安装" {
		t.Fatal(entry, err)
	}
}

func TestCLIInstallCancellation(t *testing.T) {
	started := make(chan struct{})
	stopped := make(chan struct{})
	transport := serviceRoundTrip(func(req *http.Request) (*http.Response, error) {
		close(started)
		<-req.Context().Done()
		close(stopped)
		return nil, req.Context().Err()
	})
	c, r := installCatalog(t, t.TempDir(), nil, transport)
	lifetime, end := context.WithCancel(t.Context())
	r.Lifetime = lifetime
	defer end()
	request, cancel := context.WithCancel(t.Context())
	defer cancel()
	if _, pending, err := c.Install(request, "github", nil); err != nil || !pending {
		t.Fatal(err)
	}
	cancel()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("request ended installation")
	}
	select {
	case <-stopped:
		t.Fatal("request ended installation")
	default:
	}
	end()
	select {
	case <-stopped:
	case <-time.After(time.Second):
		t.Fatal("service shutdown did not cancel download")
	}
	for deadline := time.Now().Add(time.Second); ; {
		running := r.Installing()
		if !running {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("left installer running")
		}
		time.Sleep(time.Millisecond)
	}
	if r.InstalledProgram() != "" {
		t.Fatal("cancelled installation published")
	}
}

func TestSetupProgramInventory(t *testing.T) {
	home := t.TempDir()
	t.Setenv("PATH", home)
	marker := filepath.Join(home, "started")
	if err := os.WriteFile(filepath.Join(home, "node"), []byte("#!/bin/sh\n: > "+marker+"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	c, _ := New()
	c, err := c.WithBuiltins(serviceStore{}, home, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	programs := c.Programs()
	if len(programs) != 2 || programs[0].Command != "node" || !programs[0].Installed || programs[1].Command != "ncm-cli" || programs[1].Installed || programs[0].Install != nil || programs[1].Install != nil {
		t.Fatal(programs)
	}
	if _, err = os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("ran a program during discovery")
	}
}
