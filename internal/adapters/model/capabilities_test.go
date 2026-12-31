package model

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestPublicCapabilities(t *testing.T) {
	home := t.TempDir()
	spec, ok := LoadCapabilities(home).Lookup("alibaba-token-plan-cn", "qwen4-max")
	if !ok || !slices.Contains(spec.Thinking, "low") || spec.ContextWindow != 1000000 {
		t.Fatal(spec)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("If-None-Match") == "v1" {
			w.WriteHeader(304)
			return
		}
		w.Header().Set("ETag", "v1")
		z, _ := gzip.NewReader(bytes.NewReader(bundled))
		defer z.Close()
		io.Copy(w, z)
	}))
	defer srv.Close()
	req, _ := http.NewRequest("GET", srv.URL, nil)
	next, raw, err := fetchCatalog(srv.Client(), req)
	if err != nil || next.tag != "v1" {
		t.Fatal(err)
	}
	if err = StoreCapabilities(home, raw); err != nil {
		t.Fatal(err)
	}
	req.Header.Set("If-None-Match", LoadCapabilities(home).tag)
	if c, _, err := fetchCatalog(srv.Client(), req); c != nil || err != nil {
		t.Fatal(err)
	}
	if _, err = parseCatalog([]byte("{}"), ""); err == nil {
		t.Fatal("invalid update accepted")
	}
	if err = os.WriteFile(filepath.Join(home, "models.dev.json.gz"), []byte("bad"), 0600); err != nil {
		t.Fatal(err)
	}
	if LoadCapabilities(home) != builtinCapabilities() {
		t.Fatal("missing fallback")
	}
}
