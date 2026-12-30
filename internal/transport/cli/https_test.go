package cli

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	daemon "github.com/dearsprout/sprout/internal/bootstrap"
	"github.com/dearsprout/sprout/internal/transport/cli/control"
)

func TestHTTPSCommands(t *testing.T) {
	home, err := os.MkdirTemp("/tmp", "sprout-cli-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(home)
	t.Setenv("SPROUT_HOME", home)
	t.Setenv("SPROUT_CONFIG", "")
	t.Setenv("SPROUT_WORKSPACE_DIR", filepath.Join(home, "workspace"))
	t.Setenv("SPROUT_CACHE_DIR", filepath.Join(home, "cache"))
	t.Setenv("SPROUT_LISTEN", "127.0.0.1:0")
	t.Setenv("SPROUT_BROWSER", "disabled")
	t.Setenv("SPROUT_HTTPS", "false")
	if err := os.Unsetenv("SPROUT_HTTPS"); err != nil {
		t.Fatal(err)
	}
	host := daemon.Commands()
	run := func(args ...string) string {
		t.Helper()
		var out, msg bytes.Buffer
		if err := Run(t.Context(), host, args, &out, &msg); err != nil {
			t.Fatal(args, err)
		}
		if len(args) > 1 && args[1] == "reset" && !strings.Contains(msg.String(), "重新信任") {
			t.Fatal("missing reset warning")
		}
		return out.String()
	}
	command := func(op string) control.HTTPSResult {
		t.Helper()
		var v control.HTTPSResult
		if err := json.Unmarshal([]byte(run("https", op, "--json")), &v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	if v := command("status"); v.Enabled || v.Running {
		t.Fatal(v)
	}
	if v := command("enable"); !v.Enabled || v.Running || !command("status").Enabled {
		t.Fatal(v)
	}
	if _, err = os.Lstat(filepath.Join(home, "tls")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("offline enable should only save configuration")
	}
	if command("disable").Enabled {
		t.Fatal("disable")
	}
	configPath := filepath.Join(home, "config.yaml")
	saved, err := os.ReadFile(configPath)
	if err != nil || !bytes.Contains(saved, []byte("https: false")) {
		t.Fatal("missing saved configuration", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- Run(ctx, host, []string{"run", "--https"}, io.Discard, io.Discard) }()
	defer func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(20 * time.Second):
			t.Error("shutdown timeout")
		}
	}()
	for end := time.Now().Add(15 * time.Second); time.Now().Before(end); {
		if _, err = host.Probe(ctx, home); err == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err != nil {
		t.Fatal(err)
	}
	status := command("status")
	if !status.Enabled || !status.Running || !strings.HasPrefix(status.URL, "https://127.0.0.1:") || !strings.HasPrefix(status.CertificateURL, "http://127.0.0.1:") || len(status.Fingerprint) != 95 || status.ExpiresAt == "" {
		t.Fatal(status)
	}
	if b, err := os.ReadFile(configPath); err != nil || !bytes.Equal(saved, b) {
		t.Fatal("run --https changed settings")
	}
	httpURL := strings.Replace(status.URL, "https://", "http://", 1)
	for _, args := range [][]string{{"status"}, {"ui", "--no-open"}, {"start", "--https"}} {
		text := run(args...)
		if !strings.Contains(text, httpURL+"\n"+status.URL) {
			t.Fatal(args, text)
		}
	}
	if s := run("status", "--json"); !strings.Contains(s, `"httpsUrl":"`+status.URL+`"`) {
		t.Fatal(s)
	}
	if v := command("disable"); v.Enabled || !v.Running || strings.Contains(run("status"), "https://") {
		t.Fatal(v)
	}
	if v := command("enable"); !v.Enabled || v.Fingerprint != status.Fingerprint {
		t.Fatal("enable", v)
	}
	download := func() *http.Client {
		res, err := http.Get(status.CertificateURL)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		raw, err := io.ReadAll(res.Body)
		if err != nil {
			t.Fatal(err)
		}
		ca, err := x509.ParseCertificate(raw)
		if err != nil {
			t.Fatal(err)
		}
		roots := x509.NewCertPool()
		roots.AddCert(ca)
		client := &http.Client{Timeout: 15 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots}, ForceAttemptHTTP2: true}}
		t.Cleanup(client.CloseIdleConnections)
		return client
	}
	client := download()
	res, err := client.Post(status.URL+"/api/v1/server/reset", "application/json", strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.ProtoMajor != 2 || res.StatusCode != 200 || command("status").Fingerprint != status.Fingerprint {
		t.Fatal("assistant reset lost HTTPS")
	}
	if v := command("reset"); v.Fingerprint == status.Fingerprint || !v.Enabled || v.URL != status.URL {
		t.Fatal("reset failed", v)
	}
	client.CloseIdleConnections()
	if r, err := client.Get(status.URL + "/healthz"); err == nil {
		r.Body.Close()
		t.Fatal("old root accepted")
	}
	res, err = download().Get(status.URL + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 200 {
		t.Fatal(res.StatusCode)
	}
	if command("disable").Enabled {
		t.Fatal("could not use the new generation's settings writer")
	}
}

func TestHTTPSStartOverride(t *testing.T) {
	home := filepath.Join(t.TempDir(), "instance")
	t.Setenv("SPROUT_HOME", home)
	t.Setenv("SPROUT_CONFIG", "")
	t.Setenv("SPROUT_HTTPS", "false")
	host := daemon.Commands()
	load := host.Load
	seen := false
	host.Load = func(home, config string, overrides map[string]string) (control.Instance, error) {
		cfg, err := load(home, config, overrides)
		if err == nil {
			for _, v := range control.DaemonCommand("sprout", cfg).Env {
				if strings.HasPrefix(v, "SPROUT_HTTPS=") {
					seen = v == "SPROUT_HTTPS=true"
				}
			}
		}
		return cfg, err
	}
	host.Probe = func(context.Context, string) (control.Status, error) { return control.Status{Ready: true}, nil }
	if err := Run(t.Context(), host, []string{"start", "--https"}, io.Discard, io.Discard); err != nil || !seen {
		t.Fatal("override missing", err)
	}
}
