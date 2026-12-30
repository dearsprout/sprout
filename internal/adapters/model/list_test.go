package model

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"

	data "github.com/dearsprout/sprout/internal/features/modelsettings/contract"
)

func TestListModels(t *testing.T) {
	const key = "sk-list-private-value"
	transport := func(u *url.URL) *http.Transport { return &http.Transport{} }
	t.Run("explicit endpoint", func(t *testing.T) {
		h := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != "GET" || r.URL.RequestURI() != "/v1/models" || r.Header.Get("Authorization") != "Bearer "+key {
				t.Error("wrong model directory request")
			}
			fmt.Fprint(w, `{"data":[{"id":"z/image"},{"id":"audio"},{"id":"embedding"},{"id":"audio"},{"id":"chat"}]}`)
		}))
		defer h.Close()
		ids, err := NewModelDirectory(h.URL+"/v1/models", key, transport).List(t.Context())
		if err != nil || !slices.Equal(ids, []string{"z/image", "audio", "embedding", "chat"}) {
			t.Fatal(ids, err)
		}
	})
	for _, status := range []int{200, 302, 401, 403, 404, 405, 429, 501, 502} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			h := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/models" {
					t.Error("redirect followed")
				}
				w.Header().Set("x-request-id", key)
				w.Header().Set("Location", "/unexpected")
				w.WriteHeader(status)
				fmt.Fprintf(w, `{"data":[{"id":"%s"}],"error":{"message":"rate limit %s other-private-text"}}`, key, key)
			}))
			defer h.Close()
			ids, err := NewModelDirectory(h.URL+"/models", key, transport).List(t.Context())
			if len(ids) > 0 || err == nil || strings.Contains(err.Error(), key) || strings.Contains(err.Error(), "other-private-text") {
				t.Fatal("unsafe failure")
			}
			if errors.Is(err, data.ErrInvalidKey) != (status == 401 || status == 403) {
				t.Fatal("wrong credential result", status)
			}
			if errors.Is(err, data.ErrListUnsupported) != (status == 404 || status == 405 || status == 501) {
				t.Fatal(err)
			}
			if status == 429 && !strings.Contains(err.Error(), "rate limit") {
				t.Fatal(err)
			}
		})
	}
	if _, err := NewModelDirectory("wss://example.org/ws", key, transport).List(t.Context()); !errors.Is(err, data.ErrListUnsupported) {
		t.Fatal(err)
	}
}
