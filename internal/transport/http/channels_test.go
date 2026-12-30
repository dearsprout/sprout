package http

import (
	"context"
	"errors"
	channel "github.com/dearsprout/sprout/internal/transport/channels"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestChannelDirectoryDistinguishesEmptyFromUnavailable(t *testing.T) {
	assert := func(handler http.Handler, path string, status int, fragment string) {
		t.Helper()
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "http://localhost"+path, nil))
		if w.Code != status || !strings.Contains(w.Body.String(), fragment) {
			t.Fatalf("GET %s = %d %s", path, w.Code, w.Body)
		}
	}
	empty := newTestServer(nil, Config{})
	assert(empty, "/api/v1/channels", http.StatusOK, "[]")
	assert(empty, "/api/v1/channels/missing", http.StatusNotFound, "channel not found")
	assert(empty, "/api/v1/channels/%20", http.StatusBadRequest, "invalid")

	var readFailed bool
	catalog, err := channel.New(
		channel.Registration{ID: "example", Name: "Example", Description: "Fixture channel",
			ReadStatus: func(context.Context) (channel.Status, error) {
				if readFailed {
					return "", errors.New("fixture details must stay private")
				}
				return channel.LinkPending, nil
			}},
		channel.Registration{ID: "offline", Name: "Offline",
			ReadStatus: func(context.Context) (channel.Status, error) { return channel.Unavailable, nil }},
	)
	if err != nil {
		t.Fatal(err)
	}
	handler := newTestServer(nil, Config{Channels: catalog})
	assert(handler, "/api/v1/channels", http.StatusOK, `"status":"link_pending","available":true`)
	assert(handler, "/api/v1/channels/offline", http.StatusOK, `"status":"unavailable","available":false`)
	readFailed = true
	assert(handler, "/api/v1/channels", http.StatusServiceUnavailable, `{"error":"channel status unavailable","code":"unavailable"}`)
	assert(handler, "/api/v1/channels/example", http.StatusServiceUnavailable, `{"error":"channel status unavailable","code":"unavailable"}`)
	readFailed = false
	assert(handler, "/api/v1/channels/example", http.StatusOK, `"id":"example"`)
}
