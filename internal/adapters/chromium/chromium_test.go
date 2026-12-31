package chromium

import (
	browsercontract "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
)

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestPublicAddress(t *testing.T) {
	allowed := []string{"93.184.215.14", "2606:4700::1111"}
	blocked := []string{
		"0.0.0.0", "127.0.0.1", "10.0.0.7", "172.20.1.1", "192.168.1.1",
		"169.254.169.254", "100.64.0.1", "198.18.0.1", "192.0.2.2", "203.0.113.4",
		"::1", "fe80::1%eth0", "::ffff:127.0.0.1", "fc00::1", "2001:db8::1",
		"64:ff9b::0a00:0001", "2002:0a00:0001::1", "239.255.255.250",
	}
	for _, ip := range allowed {
		if !publicAddress(netip.MustParseAddr(ip)) {
			t.Errorf("%s should be permitted", ip)
		}
	}
	for _, ip := range blocked {
		if publicAddress(netip.MustParseAddr(ip)) {
			t.Errorf("%s should be blocked", ip)
		}
	}
}

func TestChromiumRejectedLaunchCleansProfile(t *testing.T) {
	if _, err := ResolveExecutable("/usr/bin/false"); err != nil {
		t.Skipf("test shell program unavailable: %v", err)
	}
	dir := t.TempDir()
	t.Setenv("TMPDIR", dir)
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	e, err := New(Config{Executable: "/usr/bin/false"}).Launch(ctx)
	if e != nil || !errors.Is(err, browsercontract.ErrUnavailable) {
		t.Fatalf("launch = %v, %v", e, err)
	}
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 0 {
		t.Fatalf("profile remained after failed launch: %v, %v", files, err)
	}
}

func TestChromiumLongProfilePath(t *testing.T) {
	executable := os.Getenv("SPROUT_TEST_CHROMIUM")
	if executable == "" {
		t.Skip("set SPROUT_TEST_CHROMIUM to test against an installed browser")
	}
	if _, err := ResolveExecutable(executable); err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(t.TempDir(), strings.Repeat("d", 60))
	if err := os.Mkdir(home, 0o700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	e, err := New(Config{Executable: executable, ProfileDir: filepath.Join(home, "browser-profiles")}).Launch(ctx)
	if err != nil {
		t.Fatal(err)
	}
	e.Close()
}

func TestPrepareProfiles(t *testing.T) {
	home := t.TempDir()
	profiles := filepath.Join(home, "browser-profiles")
	if err := PrepareProfiles(profiles); err != nil {
		t.Fatal(err)
	}
	stale, err := createProfile(profiles)
	if err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(home, "keep.txt")
	if err := os.WriteFile(outside, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(stale, "link")); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(profiles, profilePrefix+"100")
	if err := os.Symlink(stale, link); err != nil {
		t.Fatal(err)
	}
	unmarked := filepath.Join(profiles, profilePrefix+"101")
	if err := os.Mkdir(unmarked, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := PrepareProfiles(profiles); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(stale); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("abandoned profile remained: %v", err)
	}
	if _, err := os.Lstat(stale + ownerSuffix); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("abandoned owner record remained: %v", err)
	}
	for _, path := range []string{outside, link, unmarked, profiles} {
		if _, err := os.Lstat(path); err != nil {
			t.Fatalf("unowned path %s was removed: %v", filepath.Base(path), err)
		}
	}
	rootLink := filepath.Join(home, "linked-profiles")
	if err := os.Symlink(profiles, rootLink); err != nil {
		t.Fatal(err)
	}
	if err := PrepareProfiles(rootLink); err == nil {
		t.Fatal("profile directory symlink was accepted")
	}
	parentLink := filepath.Join(t.TempDir(), "linked-home")
	if err := os.Symlink(home, parentLink); err != nil {
		t.Fatal(err)
	}
	if err := PrepareProfiles(filepath.Join(parentLink, "browser-profiles")); err == nil {
		t.Fatal("profile parent symlink was accepted")
	}
}

func TestPrepareProfilesWaitsForLastWrite(t *testing.T) {
	profiles := filepath.Join(t.TempDir(), "browser-profiles")
	stale, err := createProfile(profiles)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), "/bin/sh", "-c",
		`IFS= read -r complete && mkdir -p "$1" && printf '%s' "$complete" > "$1/Preferences"`, "profile-writer", stale)
	isolateProcess(cmd)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer stdin.Close()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	waited := false
	defer func() {
		if !waited {
			_ = stdin.Close()
			_ = cmd.Wait()
		}
	}()
	if err := setProfileGroup(stale, cmd.Process.Pid); err != nil {
		t.Fatal(err)
	}

	result := make(chan error, 1)
	go func() { result <- PrepareProfiles(profiles) }()
	select {
	case err := <-result:
		t.Fatalf("profile cleanup returned while group was still writing: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	if _, err := os.Stat(stale + ownerSuffix); err != nil {
		t.Fatalf("owner record discarded before group exit: %v", err)
	}
	if _, err := io.WriteString(stdin, "last write\n"); err != nil {
		t.Fatal(err)
	}
	err = cmd.Wait()
	waited = true
	if err != nil {
		t.Fatal(err)
	}
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{stale, stale + ownerSuffix} {
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("profile path remained after group exit: %v", err)
		}
	}
}

func TestChromiumBrowser(t *testing.T) {
	executable := os.Getenv("SPROUT_TEST_CHROMIUM")
	if executable == "" {
		t.Skip("set SPROUT_TEST_CHROMIUM to test against an installed browser")
	}
	var denied atomic.Int32
	private := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		denied.Add(1)
		_, _ = io.WriteString(w, "private")
	}))
	defer private.Close()
	fixture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/redirect":
			http.Redirect(w, r, private.URL, http.StatusFound)
			return
		case "/next":
			_, _ = io.WriteString(w, "<title>Destination</title><p>next page</p>")
			return
		case "/download":
			w.Header().Set("Content-Disposition", `attachment; filename="sprout-browser-fixture.bin"`)
			w.Header().Set("Content-Type", "application/octet-stream")
			_, _ = io.WriteString(w, "download must not persist")
			return
		}
		w.Header().Set("Content-Type", "text/html")
		_, _ = fmt.Fprintf(w, `<!doctype html><title>Browser fixture</title>
			<label>Entry<input type=text name=entry></label><span id=echo></span>
			<input type=password aria-label=password><input type=file aria-label=file>
			<p id=profile></p><a href=/next>Continue</a>
			<a href=/next target=_blank>Open elsewhere</a>
			<img alt="" src=%q>
			<script>
				document.querySelector("#profile").textContent = document.cookie ? "returning profile" : "fresh profile";
				document.cookie = "sprout_browser_test=1";
				document.querySelector("[name=entry]").addEventListener("input", event => {
					document.querySelector("#echo").textContent = event.target.value;
				});
			</script>`, private.URL)
	}))
	defer fixture.Close()

	dir := filepath.Join(t.TempDir(), "browser-profiles")
	if err := PrepareProfiles(dir); err != nil {
		t.Fatal(err)
	}
	l := New(Config{Executable: executable, ProfileDir: dir})
	l.testTarget = strings.TrimPrefix(fixture.URL, "http://")
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	first, err := l.Launch(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	page, err := first.Navigate(ctx, fixture.URL)
	if err != nil || page.Title != "Browser fixture" || !strings.Contains(page.Text, "fresh profile") {
		t.Fatalf("navigate = %+v, %v", page, err)
	}
	for _, element := range page.Elements {
		if element.Name == "password" || element.Name == "file" {
			t.Fatalf("sensitive field was returned: %+v", element)
		}
	}
	if err := recheckScreen(ctx, first); err != nil {
		t.Fatal(err)
	}
	oldRef := refNamed(t, page, "Entry")
	page, err = first.Type(ctx, oldRef, "本机浏览器")
	if err != nil || !strings.Contains(page.Text, "本机浏览器") {
		t.Fatalf("type = %+v, %v", page, err)
	}
	page, err = first.Type(ctx, oldRef, "retry")
	if err != nil || !strings.Contains(page.Text, "retry") {
		t.Fatalf("reuse in the same document = %+v, %v", page, err)
	}
	openElsewhere := refNamed(t, page, "Open elsewhere")
	firstTabs, tabErr := first.(browsercontract.TabEngine).Tabs(ctx)
	if tabErr != nil {
		t.Fatal(tabErr)
	}
	if _, err := first.Click(ctx, openElsewhere); err != nil {
		t.Fatalf("secondary target = %v", err)
	}
	page, err = first.(browsercontract.TabEngine).SwitchTab(ctx, firstTabs[0].ID, "")
	if err != nil {
		t.Fatal(err)
	}
	oldRef = refNamed(t, page, "Continue")
	first.ResetReferences()
	if _, err := first.Click(ctx, oldRef); !errors.Is(err, browsercontract.ErrStale) {
		t.Fatalf("reference after handing off control = %v", err)
	}
	page, err = first.Inspect(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := first.Click(ctx, oldRef); !errors.Is(err, browsercontract.ErrStale) {
		t.Fatalf("pre-handoff reference after observing again = %v", err)
	}
	entry := refNamed(t, page, "Entry")
	page, err = first.Click(ctx, refNamed(t, page, "Continue"))
	if err != nil || !strings.Contains(page.Text, "next page") {
		t.Fatalf("click = %+v, %v", page, err)
	}

	second, err := l.Launch(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	page, err = second.Navigate(ctx, fixture.URL)
	if err != nil || !strings.Contains(page.Text, "fresh profile") {
		t.Fatalf("profile isolation = %+v, %v", page, err)
	}
	page, err = first.Navigate(ctx, fixture.URL)
	if err != nil || !strings.Contains(page.Text, "returning profile") {
		t.Fatalf("existing profile = %+v, %v", page, err)
	}
	if _, err := first.Type(ctx, entry, "retry"); !errors.Is(err, browsercontract.ErrStale) {
		t.Fatalf("reference from a previous document at the same URL = %v", err)
	}
	for _, target := range []string{private.URL, fixture.URL + "/redirect", "file:///etc/passwd"} {
		if page, err := second.Navigate(ctx, target); err == nil {
			t.Fatalf("blocked navigation %q: %+v", target, page)
		}
	}
	if hits := denied.Load(); hits != 0 {
		t.Fatalf("redirect or subresource reached private fixture %d times", hits)
	}
	if _, err := second.Navigate(ctx, fixture.URL+"/download"); !errors.Is(err, browsercontract.ErrBlocked) {
		t.Fatalf("server-driven download = %v", err)
	}
	if err := filepath.WalkDir(dir, func(_ string, entry os.DirEntry, err error) error {
		if err == nil && entry.Name() == "sprout-browser-fixture.bin" {
			return errors.New("browser persisted a forbidden download")
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}

	cancel()
	first.Close()
	second.Close()
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 0 {
		t.Fatalf("profiles remained after shutdown: %v, %v", files, err)
	}
}

func TestChromiumPublicHTTPS(t *testing.T) {
	executable := os.Getenv("SPROUT_TEST_CHROMIUM")
	target := os.Getenv("SPROUT_TEST_CHROMIUM_PUBLIC_URL")
	if executable == "" || target == "" {
		t.Skip("set SPROUT_TEST_CHROMIUM and SPROUT_TEST_CHROMIUM_PUBLIC_URL for an opt-in public HTTPS check")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	engine, err := New(Config{Executable: executable}).Launch(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()
	page, err := engine.Navigate(ctx, target)
	if err != nil || !strings.HasPrefix(page.URL, "https://") || page.Text == "" {
		t.Fatalf("public HTTPS: returned HTTPS=%t, nonempty text=%t, error=%v",
			strings.HasPrefix(page.URL, "https://"), page.Text != "", err)
	}
}

func recheckScreen(ctx context.Context, engine browsercontract.Engine) error {
	data, err := engine.Screenshot(ctx)
	if err != nil {
		return err
	}
	config, err := png.DecodeConfig(bytes.NewReader(data))
	if err != nil || config.Width != browsercontract.DefaultViewportWidth || config.Height != browsercontract.DefaultViewportHeight {
		return fmt.Errorf("screenshot %dx%d: %w", config.Width, config.Height, err)
	}
	return nil
}

func refNamed(t *testing.T, page browsercontract.Page, name string) string {
	t.Helper()
	for _, element := range page.Elements {
		if element.Name == name {
			return element.Ref
		}
	}
	t.Fatalf("element %q absent from %+v", name, page.Elements)
	return ""
}
