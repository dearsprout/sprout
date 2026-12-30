package settings

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/network"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	webstore "github.com/dearsprout/sprout/internal/adapters/sqlite/web"
	"github.com/dearsprout/sprout/internal/capabilities/web"
)

func TestGDELTResponsePersistedBeforeCooldown(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	until := now.Add(3 * time.Minute)
	var calls atomic.Int32
	// Loopback CONNECT fixture. Only the scheme is changed so the actual
	// network transport, GDELT decoder and SQLite store share one attempt.
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method != http.MethodConnect || req.Host != "api.gdeltproject.org:80" {
			t.Errorf("unexpected target %s %s", req.Method, req.Host)
			return
		}
		conn, rw, err := http.NewResponseController(w).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.Close()
		fmt.Fprint(rw, "HTTP/1.1 200 Connection Established\r\n\r\n")
		rw.Flush()
		if _, err := http.ReadRequest(rw.Reader); err != nil {
			t.Error(err)
			return
		}
		if calls.Add(1) == 1 {
			fmt.Fprintf(rw, "HTTP/1.1 429 Too Many Requests\r\nRetry-After: %s\r\nContent-Length: 0\r\n\r\n", until.Format(http.TimeFormat))
		} else {
			fmt.Fprint(rw, "HTTP/1.1 200 OK\r\nContent-Length: 4\r\n\r\noops")
		}
		rw.Flush()
	}))
	defer proxy.Close()
	route, err := network.New(network.Config{Mode: "proxy", ProxyURL: proxy.URL})
	if err != nil {
		t.Fatal(err)
	}
	send := route.SearchTransport(nil)
	db, err := common.Open(t.Context(), t.TempDir()+"/web.db", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.Migrate(t.Context()); err != nil {
		t.Fatal(err)
	}
	deps := SearchDeps{Store: &webstore.WebStore{DB: db}, Send: func(ctx context.Context, req web.Request) ([]byte, error) {
		req.URL = strings.Replace(req.URL, "https://", "http://", 1)
		return send(ctx, req)
	}}
	def := web.SourceDef{ID: "news", Engine: "gdelt", Weight: 1, Rate: "1/5s", Timeout: 3 * time.Second}
	check := func(status int, kind string, count int32) {
		s, err := deps.build([]web.SourceDef{def}, nil)
		if err != nil {
			t.Fatal(err)
		}
		s.Now = func() time.Time { return now }
		if _, err = s.Search(t.Context(), web.Query{Query: "PRIVATE"}); !errors.Is(err, web.ErrSearchUnavailable) {
			t.Fatal(err)
		}
		var state string
		if err = db.Pool.QueryRow("SELECT state_json FROM web_source_states WHERE source_id='@gdelt'").Scan(&state); err != nil {
			t.Fatal(err)
		}
		var saved web.State
		if err = json.Unmarshal([]byte(state), &saved); err != nil || saved.LastHTTPStatus != status || saved.LastFailure != kind || calls.Load() != count || strings.Contains(state, "PRIVATE") {
			t.Fatal(err, state, calls.Load())
		}
		if status == 429 && (!saved.OpenUntil.Equal(until) || saved.LastRetryAfter != until.Format(http.TimeFormat)) {
			t.Fatal(saved)
		}
	}
	check(429, "rate_limited", 1)
	now = until.Add(-time.Second)
	check(429, "rate_limited", 1)
	now = until
	check(200, "invalid_response", 2)
}
