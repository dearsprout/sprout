package network

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/capabilities/web"
	contract "github.com/dearsprout/sprout/internal/shared/network"
	"github.com/dearsprout/sprout/internal/shared/publicweb"
)

func TestSearchTransportChecksBeforeDialAndHidesBearer(t *testing.T) {
	route, err := New(Config{})
	if err != nil {
		t.Fatal(err)
	}
	lookups := 0
	route.lookup = func(context.Context, string, string) ([]netip.Addr, error) {
		lookups++
		return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
	}
	denied := errors.New("egress denied")
	allow := false
	reviews := 0
	send := route.SearchTransport(func(_ context.Context, url string, headers map[string]string) error {
		reviews++
		if headers["Authorization"] != "" || headers["Cookie"] != "" || headers["Content-Type"] != "application/json" || url != "https://publisher.example/api" {
			t.Error("unexpected review input")
		}
		if !allow {
			return denied
		}
		return nil
	})
	req := web.Request{URL: "https://127.0.0.1/", Body: []byte("{}"), Bearer: "fixture"}
	if _, err := send(t.Context(), req); !errors.Is(err, publicweb.ErrBlocked) || reviews != 0 {
		t.Fatal(err, reviews)
	}
	req.URL = "https://publisher.example/api"
	if _, err := send(t.Context(), req); !errors.Is(err, denied) || reviews != 1 || lookups != 0 {
		t.Fatal(err, reviews, lookups)
	}
	allow = true
	if _, err := send(t.Context(), req); !errors.Is(err, publicweb.ErrUnavailable) || reviews != 2 || lookups != 1 {
		t.Fatal(err, reviews, lookups)
	}
}

func TestSearchRetryAfter(t *testing.T) {
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	for input, want := range map[string]time.Time{
		" 42 ": now.Add(42 * time.Second),
		"0":    now,
		now.Add(120 * time.Second).Format(http.TimeFormat): now.Add(120 * time.Second),
		now.Add(-time.Minute).Format(http.TimeFormat):      {},
		"": {}, "-1": {}, "1.2": {}, "18446744073709551615": {}, "bad": {},
	} {
		if got := retryAfter(input, now); !got.Equal(want) {
			t.Errorf("%q got %v want %v", input, got, want)
		}
	}
}

func TestSearchClassifiesTLSFailureAfterProxyConnect(t *testing.T) {
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method != http.MethodConnect || req.Host != "journal.example:443" {
			t.Errorf("unexpected request %s %s", req.Method, req.Host)
		}
		conn, rw, err := http.NewResponseController(w).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.Close()
		rw.WriteString("HTTP/1.1 200 Connection Established\r\n\r\n")
		rw.Flush()
		if _, err := rw.ReadByte(); err != nil {
			t.Error(err)
			return
		}
		rw.WriteString("not TLS")
		rw.Flush()
	}))
	defer proxy.Close()
	route, err := New(Config{Mode: "proxy", ProxyURL: proxy.URL})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	_, err = route.SearchTransport(nil)(ctx, web.Request{URL: "https://journal.example/search?q=private"})
	if !errors.Is(err, contract.ErrTLS) || !errors.Is(err, publicweb.ErrUnavailable) || strings.Contains(err.Error(), "private") {
		t.Fatal(err)
	}
}
