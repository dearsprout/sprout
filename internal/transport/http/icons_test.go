package http

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	icons "github.com/dearsprout/sprout/internal/features/icons"
)

func TestIconByName(t *testing.T) {
	server := New(nil, Config{})
	get := func(name, host, origin, etag string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "http://"+host+"/api/v1/icons/"+name, nil)
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		req.Header.Set("If-None-Match", etag)
		w := httptest.NewRecorder()
		server.ServeHTTP(w, req)
		return w
	}
	const host = "localhost:8780"
	data, err := icons.PNG("open_book")
	if err != nil {
		t.Fatal(err)
	}
	tag := fmt.Sprintf(`"%x"`, sha256.Sum256(data))
	w := get("open_book", host, "", "")
	if w.Code != 200 || !bytes.Equal(w.Body.Bytes(), data) || w.Header().Get("ETag") != tag ||
		w.Header().Get("Content-Type") != "image/png" || w.Header().Get("Cache-Control") != "private, no-cache" || w.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("bad icon: %d %v", w.Code, w.Header())
	}
	if w = get("open_book", host, "", tag); w.Code != 304 || w.Body.Len() != 0 {
		t.Fatal("cache miss", w.Code)
	}
	for _, name := range []string{"missing_icon", "open_book.png", "OPEN_BOOK", "x%2Fopen_book"} {
		if w = get(name, host, "", ""); w.Code != 404 {
			t.Fatalf("%s: %d", name, w.Code)
		}
	}
	if get("open_book", "invalid.example", "", "").Code != 403 || get("open_book", host, "https://other.example", "").Code != 403 {
		t.Fatal("icon route missed host or origin checks")
	}
}
