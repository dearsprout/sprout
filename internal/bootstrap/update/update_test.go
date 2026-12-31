package update

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	releaseinfo "github.com/dearsprout/sprout/internal/bootstrap/release"
	"github.com/dearsprout/sprout/internal/bootstrap/service"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	"github.com/dearsprout/sprout/internal/config"
	"github.com/dearsprout/sprout/internal/transport/cli/control"
)

func TestReleaseAddressAndVersion(t *testing.T) {
	for _, bad := range []string{"", "1", "1.0", "v1.2.3", "01.0.0", "1.0.0-02", "1.0.0/..", "dev"} {
		if validVersion(bad) {
			t.Fatal(bad)
		}
	}
	for _, v := range []string{"0.1.0", "1.0.1-alpha.5", "2.1.0+build.33"} {
		if !validVersion(v) {
			t.Fatal(v)
		}
	}
	for _, bad := range []string{"http://example.invalid", "http://127.0.0.1.other", "https://u:p@example.invalid", "file:///x", "https://example.invalid/?id=1"} {
		if _, err := releaseinfo.Address(bad); err == nil {
			t.Fatal(bad)
		}
	}
	for _, good := range []string{"http://127.0.0.1:1234", "http://[::1]:1234", "https://example.invalid/releases"} {
		if _, err := releaseinfo.Address(good); err != nil {
			t.Fatal(err)
		}
	}
	if _, e := releaseinfo.Address(""); e == nil || e.Error() != "未设置发布地址" {
		t.Fatal(e)
	}
}

func TestReleaseDirectory(t *testing.T) {
	const root = "https://example.org/account/project"
	for _, tc := range []struct{ base, version, want string }{
		{root, "", root},
		{root, "1.2.3", root + "/1.2.3"},
		{root + "/releases/latest/download/", "", root + "/releases/latest/download"},
		{root + "/releases/latest/download", "1.2.3-rc.1+build", root + "/releases/download/v1.2.3-rc.1+build"},
		{root + "/releases/latest/download/files", "1.2.3", root + "/releases/latest/download/files/1.2.3"},
	} {
		if got := releaseDirectory(ReleaseBase(tc.base), tc.version); got != tc.want {
			t.Fatalf("directory = %q, want %q", got, tc.want)
		}
	}
}

func TestReleaseRedirectPolicy(t *testing.T) {
	const origin = "https://example.org/manifest.json"
	for _, tc := range []struct {
		from, to string
		allow    bool
	}{
		{origin, "https://assets.example.org/download?signature=test", true},
		{origin, "http://assets.example.org/download", false},
		{origin, "https://user@assets.example.org/download", false},
		{origin, "https://127.0.0.1/", false},
		{origin, "https://localhost./", false},
		{origin, "https://[::1]/", false},
		{origin, "https://[::ffff:10.1.2.3]/", false},
		{origin, "https://192.168.0.1/", false},
		{origin, "https://169.254.169.254/", false},
		{"https://localhost/", "http://localhost/", false},
		{"http://localhost/", "http://example.org/", false},
		{"http://localhost/", "https://192.168.0.1/", false},
	} {
		from := httptest.NewRequest("GET", tc.from, nil)
		req := httptest.NewRequest("GET", tc.to, nil)
		for _, key := range []string{"Authorization", "Proxy-Authorization", "Cookie", "Referer"} {
			req.Header.Set(key, "private")
		}
		err := releaseRedirect(req, []*http.Request{from})
		if (err == nil) != tc.allow || err == nil && (len(req.Header) != 1 || req.UserAgent() != "") {
			t.Fatalf("unexpected redirect policy for %s to %s: %v", tc.from, tc.to, err)
		}
	}
}

func TestReleaseRedirectChain(t *testing.T) {
	var count atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		count.Add(1)
		if r.Referer() != "" || r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" || r.UserAgent() != "" {
			t.Error("unexpected release request metadata")
		}
		var left int
		if _, err := fmt.Sscanf(r.URL.Path, "/%d", &left); err != nil {
			t.Error(err)
		}
		if left > 0 {
			http.SetCookie(w, &http.Cookie{Name: "session", Value: "private"})
			http.Redirect(w, r, fmt.Sprintf("/%d?signature=test", left-1), http.StatusFound)
			return
		}
		io.WriteString(w, r.URL.Query().Get("signature"))
	}))
	defer server.Close()
	cfg := Options{}
	body, err := cfg.fetch(t.Context(), server.URL+"/5")
	if err != nil {
		t.Fatal(err)
	}
	defer body.Close()
	if b, err := io.ReadAll(body); err != nil || string(b) != "test" || count.Swap(0) != 6 {
		t.Fatal("expected five redirects and signed target", err)
	}
	if body, err := cfg.fetch(t.Context(), server.URL+"/6"); err == nil {
		body.Close()
		t.Fatal("accepted sixth redirect")
	}
	if count.Load() != 6 {
		t.Fatal("unexpected redirect count", count.Load())
	}
}

func TestUpdateChecksAndIdleAdmission(t *testing.T) {
	store, ctx := sqltest.Database(t)
	home := t.TempDir()
	sqltest.Require(t, os.Chmod(home, 0700))
	old := releaseinfo.BuildVersion
	defer func() { releaseinfo.BuildVersion = old }()
	var calls, launched atomic.Int32
	manifest := Manifest{Version: "0.11.0", Schema: releaseinfo.BuildInfo().Schema, ConfigVersion: config.Version,
		Platforms: map[string]Asset{runtime.GOOS + "-" + runtime.GOARCH: {File: "sprout", Size: 1, SHA256: strings.Repeat("0", 64)}}}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.RequestURI != "/manifest.json" && r.RequestURI != "/0.11.0/manifest.json" {
			t.Error("unexpected release path", r.RequestURI)
		}
		if r.Method != "GET" || r.UserAgent() != "" || r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
			t.Error("unexpected request metadata")
		}
		_ = json.NewEncoder(w).Encode(manifest)
	}))
	defer server.Close()
	t.Setenv("SPROUT_RELEASE_URL", server.URL)
	u := &Service{Config: Options{Config: config.Config{Home: home, Updates: config.Updates{Mode: "notify"}}}, Store: store, Launch: func(context.Context, string) error { launched.Add(1); return nil }}
	tick := u.Periodic().Run
	releaseinfo.BuildVersion = "dev"
	sqltest.Require(t, tick(ctx, time.Now()))
	releaseinfo.BuildVersion = "0.9.0"
	u.Config.Updates.Mode = "off"
	sqltest.Require(t, tick(ctx, time.Now()))
	if calls.Load() != 0 {
		t.Fatal("development and off builds must not poll")
	}
	u.Config.Updates.Mode = "notify"
	sqltest.Require(t, tick(ctx, time.Now()))
	sqltest.Require(t, tick(ctx, time.Now().Add(23*time.Hour)))
	if calls.Load() != 1 || launched.Load() != 0 || u.Status().State != "available" {
		t.Fatal(u.Status())
	}
	sqltest.Require(t, tick(ctx, time.Now().Add(25*time.Hour)))
	if calls.Load() != 2 {
		t.Fatal(calls.Load())
	}
	u.Config.Updates.Mode = "auto"
	_, err := u.Config.Command(ctx, control.UpdateOptions{Check: true, Version: "0.11.0"})
	sqltest.Require(t, err)
	sqltest.Require(t, tick(ctx, time.Now()))
	if calls.Load() != 3 || launched.Load() != 0 {
		t.Fatal("automatic update reused a pinned check")
	}
	_, err = u.Check(ctx)
	sqltest.Require(t, err)
	session, err := store.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	_, err = store.Pool.ExecContext(ctx, `INSERT INTO browser_runs(session_id,browser_run_id,status,controller,title,expires_at) VALUES(?,'b','waiting_for_user','assistant','test',utc_now())`, session.ID)
	sqltest.Require(t, err)
	sqltest.Require(t, tick(ctx, time.Now()))
	if launched.Load() != 0 {
		t.Fatal("open window ignored")
	}
	_, err = store.Pool.ExecContext(ctx, `UPDATE browser_runs SET status='closed', controller='none' WHERE browser_run_id='b'`)
	sqltest.Require(t, err)
	sqltest.Require(t, tick(ctx, time.Now()))
	if launched.Load() != 1 {
		t.Fatal("auto did not start after idle")
	}
	if _, err = u.Apply(ctx); err == nil || launched.Load() != 1 {
		t.Fatal("duplicate update")
	}
	if _, _, err = u.Config.begin("other"); err == nil {
		t.Fatal("wrong handoff accepted")
	}
}

func TestManualUpdateWaitsForBackgroundCheck(t *testing.T) {
	server := httptest.NewServer(http.NotFoundHandler())
	defer server.Close()
	run := func(state string) (time.Duration, error) {
		var cfg Options
		cfg.Home = filepath.Join(t.TempDir(), "home")
		if err := service.EnsureHome(cfg.Home); err != nil {
			t.Fatal(err)
		}
		unlock, err := service.Lock(cfg.Home, updateLock)
		if err != nil {
			t.Fatal(err)
		}
		var s Record
		s.State = state
		if err := s.Save(cfg.Home); err != nil {
			t.Fatal(err)
		}
		release := time.AfterFunc(300*time.Millisecond, unlock)
		defer release.Stop()
		started := time.Now()
		_, err = cfg.Command(t.Context(), control.UpdateOptions{Check: true, URL: server.URL})
		return time.Since(started), err
	}
	if took, err := run("checking"); took < 300*time.Millisecond || err == nil || err.Error() == Busy().Error() {
		t.Fatal("did not wait for the check", took, err)
	}
	if _, err := run("installing"); err == nil || !strings.Contains(err.Error(), "切换版本") || failure(err).Code != "update_busy" {
		t.Fatal("running installation was not reported", err)
	}
}

func TestUpdateBackups(t *testing.T) {
	for _, changed := range []bool{false, true} {
		home := t.TempDir()
		cfg := Options{Config: config.Config{Home: home, ConfigPath: filepath.Join(home, "config.yaml"), DatabasePath: filepath.Join(home, "db")}}
		j := updateJournal{Binary: filepath.Join(home, "sprout"), PID: os.Getpid()}
		j.Update.OperationID = "test"
		for _, p := range []string{cfg.DatabasePath, cfg.DatabasePath + "-wal", cfg.ConfigPath, j.Binary} {
			sqltest.Require(t, os.WriteFile(p, []byte("original"), 0600))
		}
		sqltest.Require(t, j.backup(cfg, changed))
		st, err := os.Stat(j.dir(home))
		sqltest.Require(t, err)
		if st.Mode().Perm() != 0700 || (len(j.Files) > 1) != changed {
			t.Fatal("wrong snapshot scope")
		}
		for _, p := range []string{cfg.ConfigPath, cfg.DatabasePath, cfg.DatabasePath + "-wal"} {
			sqltest.Require(t, os.WriteFile(p, []byte("changed"), 0600))
		}
		sqltest.Require(t, j.restore(home))
		for _, p := range []string{cfg.ConfigPath, cfg.DatabasePath, cfg.DatabasePath + "-wal"} {
			b, err := os.ReadFile(p)
			sqltest.Require(t, err)
			if (string(b) == "original") != (changed || p == cfg.ConfigPath) {
				t.Fatal(p)
			}
		}
		sqltest.Require(t, j.complete(home, updateInterrupted()))
	}
}

func TestReleaseRejectsInconsistentMetadata(t *testing.T) {
	info := releaseinfo.BuildInfo()
	m := Manifest{Version: "9.0.0", Schema: info.Schema, ConfigVersion: info.ConfigVersion,
		Platforms: map[string]Asset{runtime.GOOS + "-" + runtime.GOARCH: {File: "sprout", Size: 1, SHA256: strings.Repeat("a", 64)}}}
	if m.validate("9.1.0") == nil {
		t.Fatal("wrong pinned version")
	}
	m.Schema--
	if err := m.validate(""); err == nil || failure(err).Code != "update_downgrade" {
		t.Fatal(err)
	}
	cfg := Options{Config: config.Config{Home: t.TempDir()}}
	sqltest.Require(t, os.Chmod(cfg.Home, 0700))
	status, err := cfg.Command(t.Context(), control.UpdateOptions{Check: true, URL: "http://example.invalid"})
	if err == nil || status.Error == nil || status.Error.Code != "release_url_invalid" {
		t.Fatal(status)
	}
}

func TestDownloadFailureReason(t *testing.T) {
	for _, tc := range []struct{ name, body, reason string }{
		{"short", "short", "大小不符"},
		{"interrupted", "partial", "下载中断"},
		{"digest", "changed", "SHA-256"},
		{"exec", "invalid", "未能运行"},
		{"json", "#!/bin/sh\necho invalid", "无法解析"},
		{"version", "#!/bin/sh\necho '{}'", "程序版本"},
		{"schema", `#!/bin/sh
echo '{"version":"1.2.3"}'`, "数据库"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.name == "interrupted" {
					w.Header().Set("Content-Length", "20")
				}
				io.WriteString(w, tc.body)
			}))
			defer srv.Close()
			var cfg Options
			cfg.Home = t.TempDir()
			cfg.CacheRoot = t.TempDir()
			asset := Asset{File: "sprout", Size: int64(len(tc.body)), SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(tc.body)))}
			if tc.name == "short" {
				asset.Size++
			}
			if tc.name == "digest" {
				asset.SHA256 = strings.Repeat("0", 64)
			}
			s := Record{Source: srv.URL, Release: Manifest{Version: "1.2.3", Schema: 59, ConfigVersion: 1, Platforms: map[string]Asset{runtime.GOOS + "-" + runtime.GOARCH: asset}}}
			s.OperationID = "probe"
			_, err := cfg.download(t.Context(), &s)
			if err == nil || !strings.Contains(err.Error(), tc.reason) {
				t.Fatalf("got %v, want %s", err, tc.reason)
			}
			if _, err := os.Stat(s.Download); !os.IsNotExist(err) {
				t.Fatal("failed download retained")
			}
		})
	}
}

func TestUpdateReadiness(t *testing.T) {
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if requests.Add(1) == 1 {
			w.WriteHeader(503)
			return
		}
		fmt.Fprint(w, `{"name":"sprout","ready":true}`)
	}))
	defer srv.Close()
	status := control.Status{Ready: true, PID: os.Getpid(), Version: "1.2.3", URL: srv.URL, StartedAt: time.Now()}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	if err := waitReady(ctx, status, false, func(context.Context) (control.Status, error) { return status, nil }, time.Now()); err != nil || requests.Load() != 2 {
		t.Fatal(err, requests.Load())
	}
	if err := waitReady(ctx, status, false, func(context.Context) (control.Status, error) { other := status; other.PID++; return other, nil }, time.Now()); err == nil {
		t.Fatal("accepted a different process")
	}
}

func TestUpdateTokenPreflight(t *testing.T) {
	var cfg Options
	cfg.Listen = "127.0.0.1:8888"
	cfg.Auth = "auto"
	cfg.CheckToken = func() error { return os.ErrNotExist }
	if err := cfg.preflight(Manifest{AuthDefault: "auto"}); err != nil {
		t.Fatal(err)
	}
	if err := cfg.preflight(Manifest{AuthDefault: "required"}); err == nil || failure(err).Code != "update_token_required" {
		t.Fatal(err)
	}
	cfg.Listen = "[::]:8888"
	if err := cfg.preflight(Manifest{AuthDefault: "auto"}); err == nil {
		t.Fatal("missing token accepted")
	}
	cfg.Auth = "off"
	if err := cfg.preflight(Manifest{AuthDefault: "auto"}); err != nil {
		t.Fatal(err)
	}
}

func TestOlderLatestReleaseIsNotAnInstallRequest(t *testing.T) {
	old := releaseinfo.BuildVersion
	defer func() { releaseinfo.BuildVersion = old }()
	releaseinfo.BuildVersion = "0.1.0-dev+local"
	m := Manifest{Version: "0.1.0-beta.2", Schema: releaseinfo.BuildInfo().Schema, ConfigVersion: config.Version, Platforms: map[string]Asset{runtime.GOOS + "-" + runtime.GOARCH: {File: "sprout", Size: 1, SHA256: strings.Repeat("a", 64)}}}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _ = json.NewEncoder(w).Encode(m) }))
	defer server.Close()
	cfg := Options{Config: config.Config{Home: t.TempDir()}}
	sqltest.Require(t, os.Chmod(cfg.Home, 0700))
	status, err := cfg.Command(t.Context(), control.UpdateOptions{Check: true, URL: server.URL})
	if err != nil || status.State != "idle" || status.Error != nil || status.LatestVersion != "" || status.LastCheckedAt == nil {
		t.Fatal(status, err)
	}
	_, err = cfg.Command(t.Context(), control.UpdateOptions{Check: true, URL: server.URL, Version: m.Version})
	if err == nil || failure(err).Code != "update_downgrade" {
		t.Fatal(err)
	}
}
