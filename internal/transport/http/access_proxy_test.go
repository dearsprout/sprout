package http

import (
	"bufio"
	"context"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/dearsprout/sprout/internal/capabilities/browser"
	reset "github.com/dearsprout/sprout/internal/features/reset/contract"
	voice "github.com/dearsprout/sprout/internal/features/voice/contract"
	"github.com/dearsprout/sprout/internal/shared/webassets"
)

type testReset struct{}

func (testReset) Snapshot() (reset.State, <-chan struct{})    { return reset.State{}, nil }
func (testReset) Reset(context.Context) (reset.Cursor, error) { return reset.Cursor{Epoch: 1}, nil }

// Exercise the real voice admission and WebSocket handlers without a provider.
type echoCalls struct{ VoiceCalls }

func (echoCalls) Capabilities() voice.Capabilities { return voice.Capabilities{Available: true} }
func (c echoCalls) ReserveMedia(_, _, token string) (voice.Reservation, error) {
	if token != strings.Repeat("A", 43) {
		return nil, voice.ErrUnauthorized
	}
	return c, nil
}
func (echoCalls) Release()                                       {}
func (c echoCalls) Commit(context.Context) (voice.Stream, error) { return c, nil }
func (echoCalls) Serve(conn *websocket.Conn) {
	defer conn.CloseNow()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if kind, data, err := conn.Read(ctx); err == nil {
		_ = conn.Write(ctx, kind, data)
	}
}

type accessStore struct{ voiceFixtureStore }

func (accessStore) VerifyIOSInstallation(ctx context.Context, id string, digest [32]byte) error {
	return (testBrowserDeviceAuth{}).VerifyIOSInstallation(ctx, id, digest)
}

func TestExternalAccessTLSProxy(t *testing.T) {
	assets, err := webassets.Files()
	if err != nil {
		t.Fatal(err)
	}
	manager := browser.New(t.Context(), testBrowserDeviceDirectoryStore{}, nil)
	app := New(accessStore{}, Config{ListenAddress: accessListen, Assets: assets, Voice: echoCalls{}, Browser: manager})
	a := accessFixture()
	a.now = nil
	mux := http.NewServeMux()
	mux.Handle("/", ResetHandler(testReset{}, app, nil, nil))
	mux.HandleFunc("GET /api/v1/feed/wire/batches/fixture/stream", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/x-ndjson")
		_, _ = io.WriteString(w, "{\"first\":true}\n")
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	})
	upstream := httptest.NewServer(Protect(accessListen, a, mux))
	defer upstream.Close()
	target, err := url.Parse(upstream.URL)
	if err != nil {
		t.Fatal(err)
	}
	proxy := &httputil.ReverseProxy{Rewrite: func(p *httputil.ProxyRequest) {
		p.SetURL(target)
		p.SetXForwarded()
		p.Out.Host = p.In.Host
	}}
	edge := httptest.NewUnstartedServer(proxy)
	a.PublicOrigin = "https://" + edge.Listener.Addr().String()
	a.LANOrigin = "https://127.0.0.1"
	edge.StartTLS()
	defer edge.Close()
	client := edge.Client()
	client.Timeout = 5 * time.Second
	client.Jar, err = cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	do := func(method, path, body string, want int) *http.Response {
		t.Helper()
		r, err := http.NewRequestWithContext(t.Context(), method, edge.URL+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		r.Header.Set("X-Forwarded-For", "192.168.1.27")
		r.Header.Set("X-Forwarded-Host", "attacker.test")
		r.Header.Set("X-Forwarded-Proto", "http")
		if path == "/" || path == accessPath {
			r.Header.Set("Accept", "text/html")
		}
		if method == "POST" {
			r.Header.Set("Origin", edge.URL)
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
		res, err := client.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { res.Body.Close() })
		if res.StatusCode != want {
			t.Fatalf("%s %s got %d, want %d", method, path, res.StatusCode, want)
		}
		return res
	}
	read := func(res *http.Response) string {
		t.Helper()
		data, err := io.ReadAll(res.Body)
		res.Body.Close()
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	// ReverseProxy discards the forged private XFF. The actual client IP is
	// loopback, which isn't permitted on the LAN-only site.
	lan, _ := http.NewRequestWithContext(t.Context(), "GET", edge.URL+"/healthz", nil)
	lan.Host = "127.0.0.1"
	lan.Header.Set("X-Forwarded-For", "192.168.1.9")
	if res, err := client.Do(lan); err != nil {
		t.Fatal(err)
	} else {
		res.Body.Close()
		if res.StatusCode != 403 {
			t.Fatal("forged LAN address accepted")
		}
	}
	read(do("GET", "/healthz", "", 401))
	read(do("GET", "/favicon.svg", "", 401))
	page := do("GET", "/", "", 200)
	html := read(page)
	if page.Header.Get("Content-Security-Policy") != "default-src 'none'; style-src 'unsafe-inline'; form-action 'self'; base-uri 'none'; frame-ancestors 'none'" ||
		page.Header.Get("Cache-Control") != "no-store" || page.Header.Get("Referrer-Policy") != "same-origin" || page.Header.Get("WWW-Authenticate") != "" ||
		!strings.Contains(html, `action="/_sprout/access"`) || !strings.Contains(html, "view-transition-name: sprout-logo") ||
		!strings.Contains(html, "输入访问令牌，继续和助理聊天") || strings.Contains(html, "<script") || strings.Contains(html, "{{") || strings.Contains(html, "访问令牌不正确") {
		t.Fatal("invalid self-contained login page or response policy")
	}
	read(do("POST", accessPath, "token=wrong", 401))
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	login := do("POST", accessPath, "token="+testBearer, 303)
	read(login)
	cookies := login.Cookies()
	if login.Header.Get("Location") != "/" || len(cookies) != 1 || cookies[0].Name != accessCookie || cookies[0].Path != "/" ||
		cookies[0].Domain != "" || !cookies[0].HttpOnly || !cookies[0].Secure || cookies[0].MaxAge != 43200 || cookies[0].SameSite != http.SameSiteLaxMode {
		t.Fatal("invalid secure session or redirect")
	}
	if html := read(do("GET", login.Header.Get("Location"), "", 200)); !strings.Contains(strings.ReplaceAll(html, " ", ""), "view-transition-name:sprout-logo") || !strings.Contains(html, `id="root"`) {
		t.Fatal("missing launch screen")
	}
	read(do("GET", "/healthz", "", 200))
	read(do("GET", "/api/v1/apps/style", "", 200))
	read(do("GET", "/favicon.svg", "", 200))
	read(do("POST", "/api/v1/server/reset", "{}", 200))
	read(do("GET", "/_sign-in.html", "", 404))
	for _, tc := range []struct{ method, path, first string }{
		{"GET", "/api/v1/server/reset/events", ": reset subscription\n"},
		{"GET", "/api/v1/feed/wire/batches/fixture/stream", "{\"first\":true}\n"},
	} {
		res := do(tc.method, tc.path, "", 200)
		line, err := bufio.NewReader(res.Body).ReadString('\n')
		res.Body.Close()
		if err != nil || line != tc.first {
			t.Fatalf("first frame withheld on %s: %v", tc.path, err)
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	const voicePath = "/api/v1/sessions/chat-1/voice/calls/main/stream"
	opts := &websocket.DialOptions{HTTPClient: client, HTTPHeader: http.Header{"Origin": {edge.URL}}, Subprotocols: []string{voice.Protocol, voice.TokenProtocolPrefix + strings.Repeat("A", 43)}}
	ws, _, err := websocket.Dial(ctx, voiceWSURL(edge.URL+voicePath), opts)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()
	if err := ws.Write(ctx, websocket.MessageBinary, []byte("frame")); err != nil {
		t.Fatal(err)
	}
	if kind, data, err := ws.Read(ctx); err != nil || kind != websocket.MessageBinary || string(data) != "frame" || ws.Subprotocol() != voice.Protocol {
		t.Fatal("voice frame or subprotocol lost")
	}
	client.Jar = nil
	if conn, res, err := websocket.Dial(ctx, voiceWSURL(edge.URL+voicePath), opts); err == nil || conn != nil || res == nil || res.StatusCode != 401 {
		t.Fatal("unauthenticated upgrade accepted")
	}
	headers := deviceTestHeaders()
	headers.Set("Authorization", "Bearer "+testBearer)
	deviceURL := voiceWSURL(edge.URL + "/api/v1/ios/installations/" + deviceTestID + "/browser-bridge")
	opts = &websocket.DialOptions{HTTPClient: client, HTTPHeader: headers, Subprotocols: []string{browserDeviceProtocol}}
	device, _, err := websocket.Dial(ctx, deviceURL, opts)
	if err != nil {
		t.Fatal(err)
	}
	defer device.CloseNow()
	sendBrowserDeviceTest(t, device, map[string]any{"type": "hello", "actions": []string{"observe"}})
	requireDeviceMessage(t, receiveBrowserDeviceTest(t, device), "ready")
	headers.Set("Origin", edge.URL)
	if conn, res, err := websocket.Dial(ctx, deviceURL, opts); err == nil || conn != nil || res == nil || res.StatusCode != 403 {
		t.Fatal("browser reached native-only device route")
	}
}
