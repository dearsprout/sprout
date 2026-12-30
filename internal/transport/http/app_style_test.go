package http

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	appsdata "github.com/dearsprout/sprout/internal/features/apps/contract"
)

func TestAppStyle(t *testing.T) {
	server := New(nil, Config{})
	get := func(tag string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "http://localhost:8780/api/v1/apps/style", nil)
		if tag != "" {
			req.Header.Set("If-None-Match", tag)
		}
		w := httptest.NewRecorder()
		server.ServeHTTP(w, req)
		return w
	}

	full := get("")
	if full.Code != http.StatusOK || full.Header().Get("Content-Type") != "application/json; charset=utf-8" {
		t.Fatalf("style response: %d %v", full.Code, full.Header())
	}
	var style map[string]string
	if err := json.Unmarshal(full.Body.Bytes(), &style); err != nil {
		t.Fatal(err)
	}
	if len(style) != 3 || style["css"] != appsdata.AppCSS || style["theme"] != appsdata.AppTheme {
		t.Fatal("style payload does not match the embedded CSS and theme script")
	}
	digest := sha256.New()
	for _, source := range []string{appsdata.AppCSS, appsdata.AppTheme} {
		sum := sha256.Sum256([]byte(source))
		digest.Write(sum[:])
	}
	version := hex.EncodeToString(digest.Sum(nil))
	if style["version"] != version {
		t.Fatalf("version = %q, want %q", style["version"], version)
	}
	tag := strconv.Quote(version)
	stale := get(`"stale"`)
	if stale.Code != http.StatusOK || !bytes.Equal(stale.Body.Bytes(), full.Body.Bytes()) {
		t.Fatal("a stale ETag did not return the same complete style")
	}
	match := get(tag)
	if match.Code != http.StatusNotModified || match.Body.Len() != 0 {
		t.Fatalf("matched ETag: %d, %d bytes", match.Code, match.Body.Len())
	}
	for _, w := range []*httptest.ResponseRecorder{full, stale, match} {
		if w.Header().Get("ETag") != tag || w.Header().Get("Cache-Control") != "private, no-cache" ||
			w.Header().Get("X-Content-Type-Options") != "nosniff" {
			t.Fatalf("style headers: %d %v", w.Code, w.Header())
		}
	}
}

func TestAppStyleAccess(t *testing.T) {
	server := New(nil, Config{})
	const host = "localhost:8780"
	for _, tc := range []struct {
		method, host, origin, site string
		want                       int
	}{
		{http.MethodGet, host, "http://" + host, "same-origin", http.StatusNotModified},
		{http.MethodGet, "invalid.example", "", "", http.StatusForbidden},
		{http.MethodGet, host, "https://other.example", "", http.StatusForbidden},
		{http.MethodGet, host, "", "cross-site", http.StatusForbidden},
		{http.MethodPost, host, "", "", http.StatusMethodNotAllowed},
	} {
		req := httptest.NewRequest(tc.method, "http://"+tc.host+"/api/v1/apps/style", nil)
		if tc.origin != "" {
			req.Header.Set("Origin", tc.origin)
		}
		req.Header.Set("Sec-Fetch-Site", tc.site)
		req.Header.Set("If-None-Match", "*")
		w := httptest.NewRecorder()
		server.ServeHTTP(w, req)
		if w.Code != tc.want {
			t.Errorf("%+v: got %d", tc, w.Code)
		}
	}
}
