package network

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestInstallTransportPerHop(t *testing.T) {
	var requests atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "CONNECT" || r.Host != "github.com:443" {
			t.Error(r.Method, r.Host)
		}
		requests.Add(1)
		w.WriteHeader(http.StatusForbidden)
	}))
	defer proxy.Close()
	t.Setenv("HTTPS_PROXY", proxy.URL)
	t.Setenv("NO_PROXY", "127.0.0.1")
	route, err := New(Config{})
	if err != nil {
		t.Fatal(err)
	}
	via := route.InstallTransport()
	for _, tc := range []struct {
		url     string
		blocked bool
	}{{"https://github.com/asset", false}, {"https://127.0.0.1/asset", true}} {
		req, _ := http.NewRequestWithContext(t.Context(), "GET", tc.url, nil)
		_, err := via.RoundTrip(req)
		if err == nil || errors.Is(err, ErrAddressBlocked) != tc.blocked {
			t.Fatal(tc, err)
		}
	}
	if requests.Load() != 1 {
		t.Fatal("unexpected proxy request count", requests.Load())
	}
}
