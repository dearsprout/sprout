package settings

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	server "github.com/dearsprout/sprout/internal/transport/http"
)

func accessOptions(t *testing.T) Options {
	t.Helper()
	root := t.TempDir()
	home := filepath.Join(root, "state")
	if err := os.Mkdir(home, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(home, "config.yaml")
	if err := os.WriteFile(path, []byte(`version: 1
external_access:
  public_origin: https://sprout.test:8443
  trusted_proxies: [192.168.1.4]
`), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(home, path, map[string]string{"SPROUT_WORKSPACE_DIR": filepath.Join(root, "workspace")})
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

func TestExternalAccessRotation(t *testing.T) {
	cfg := accessOptions(t)
	if _, err := cfg.OpenExternalAccess(); err == nil {
		t.Fatal("enabled without digest")
	}
	path := cfg.ExternalAccess.TokenDigestFile
	generate := func(rotate bool) string {
		t.Helper()
		token, err := cfg.GenerateAccessToken(rotate)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		digest := sha256.Sum256([]byte(token))
		decoded, err := base64.RawURLEncoding.DecodeString(token)
		if err != nil || len(decoded) != 32 || string(raw) != hex.EncodeToString(digest[:])+"\n" || bytes.Contains(raw, []byte(token)) {
			t.Fatal("invalid token or digest file")
		}
		return token
	}
	first := generate(false)
	if _, err := cfg.GenerateAccessToken(false); err == nil {
		t.Fatal("implicit overwrite")
	}
	boot := func() http.Handler {
		t.Helper()
		a, err := cfg.OpenExternalAccess()
		if err != nil {
			t.Fatal(err)
		}
		return server.Protect(cfg.Listen, a, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(200) }))
	}
	h := boot()
	for _, file := range []string{path, path + ".session-key"} {
		info, err := os.Stat(file)
		if err != nil || info.Mode().Perm() != 0600 || file != path && info.Size() != 32 {
			t.Fatal("unsafe file mode or key length")
		}
	}
	request := func(token string, cookie *http.Cookie, want int) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest("GET", "/", nil)
		r.RemoteAddr = "192.168.1.4:30000"
		r.Host = "sprout.test:8443"
		r.Header.Set("X-Forwarded-For", "198.51.100.1")
		r.Header.Set("X-Forwarded-Host", r.Host)
		r.Header.Set("X-Forwarded-Proto", "https")
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		if cookie != nil {
			r.AddCookie(cookie)
		}
		if want == 200 && cookie == nil {
			r.Header.Set("Accept", "text/html")
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("got %d, want %d", w.Code, want)
		}
		return w
	}
	cookies := request(first, nil, 200).Result().Cookies()
	if len(cookies) != 1 {
		t.Fatal("missing initial session")
	}
	h = boot()
	request("", cookies[0], 200)
	second := generate(true)
	request(first, nil, 401)
	request("", cookies[0], 401)
	request(second, nil, 200)
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	request(second, nil, 503)
	if _, err := cfg.OpenExternalAccess(); err == nil {
		t.Fatal("accepted public digest")
	}
}

func TestExternalAccessPrivateFiles(t *testing.T) {
	for _, tc := range []struct {
		name, suffix string
		mode         os.FileMode
		size         int
	}{
		{"key public", ".session-key", 0644, 32},
		{"key truncated", ".session-key", 0600, 31},
		{"key long", ".session-key", 0600, 33},
		{"key symlink", ".session-key", 0, 32},
		{"digest symlink", "", 0, 64},
		{"digest public", "", 0640, 64},
		{"digest truncated", "", 0600, 63},
		{"digest long", "", 0600, 66},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := accessOptions(t)
			if tc.suffix != "" {
				if _, err := cfg.GenerateAccessToken(false); err != nil {
					t.Fatal(err)
				}
			}
			path := cfg.ExternalAccess.TokenDigestFile + tc.suffix
			if tc.mode == 0 {
				if err := os.Symlink(path+".target", path); err != nil {
					t.Fatal(err)
				}
				path += ".target"
				tc.mode = 0600
			}
			if err := os.WriteFile(path, bytes.Repeat([]byte("a"), tc.size), tc.mode); err != nil {
				t.Fatal(err)
			}
			if _, err := cfg.OpenExternalAccess(); err == nil {
				t.Fatal("accepted unsafe credential")
			}
		})
	}
}
