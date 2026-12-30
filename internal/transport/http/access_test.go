package http

import (
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/shared/webassets"
)

const (
	accessListen = "192.168.1.6:8780"
	publicSite   = "https://sprout.test:8443"
	lanSite      = "https://sprout.test"
	testBearer   = "synthetic-test-token"
	// Issued by the previous executable's setSession at Unix 1800000000,
	// with key bytes 00 through 1f and the synthetic token above.
	migratedCookie = "1800043200.ee4b59d7fedf2432b7880ea9951dff8fd6b543c0183f5a1330b003ba66432291"
)

func accessFixture() *ExternalAccess {
	a := &ExternalAccess{
		PublicOrigin: publicSite, LANOrigin: lanSite,
		TrustedProxies: []netip.Addr{netip.MustParseAddr("192.168.1.4"), netip.MustParseAddr("127.0.0.1")},
		LANCIDRs:       []netip.Prefix{netip.MustParsePrefix("192.168.1.0/24"), netip.MustParsePrefix("fd00::/8")},
		ReadDigest:     func() ([32]byte, error) { return sha256.Sum256([]byte(testBearer)), nil },
		now:            func() time.Time { return time.Unix(1800000000, 0) },
	}
	for i := range a.SessionKey {
		a.SessionKey[i] = byte(i)
	}
	return a
}

func forwardedRequest(method, path string, body io.Reader) *http.Request {
	r := httptest.NewRequest(method, path, body)
	r.RemoteAddr = "192.168.1.4:33444"
	r.Host = strings.TrimPrefix(publicSite, "https://")
	r.Header.Set("X-Forwarded-For", "192.168.1.27")
	r.Header.Set("X-Forwarded-Host", r.Host)
	r.Header.Set("X-Forwarded-Proto", "https")
	return r
}

func checkAccess(t *testing.T, h http.Handler, r *http.Request, want int) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != want {
		t.Fatalf("%s %s got %d, want %d", r.Method, r.URL.Path, w.Code, want)
	}
	return w
}

func TestAccessTrustBoundary(t *testing.T) {
	const path = "/api/v1/apps/style"
	h := Protect(accessListen, accessFixture(), New(nil, Config{ListenAddress: accessListen}))
	for _, tc := range []struct {
		name   string
		change func(*http.Request)
		want   int
	}{
		{"native", nil, 200},
		{"browser", func(r *http.Request) {
			r.Header.Set("Origin", publicSite)
			r.Header.Set("Sec-Fetch-Site", "same-origin")
		}, 200},
		{"second proxy", func(r *http.Request) { r.RemoteAddr = "[::ffff:127.0.0.1]:2222" }, 200},
		{"private client public site", func(r *http.Request) { r.Header.Del("Authorization") }, 401},
		{"public client public site", func(r *http.Request) { r.Header.Set("X-Forwarded-For", "198.51.100.10"); r.Header.Del("Authorization") }, 401},
		{"fake proxy", func(r *http.Request) { r.RemoteAddr = "192.168.1.55:9999" }, 403},
		{"invalid peer", func(r *http.Request) { r.RemoteAddr = "invalid" }, 403},
		{"unknown host", func(r *http.Request) { r.Host = "unknown.test"; r.Header.Set("X-Forwarded-Host", r.Host) }, 403},
		{"listen host", func(r *http.Request) { r.Host = accessListen; r.Header = make(http.Header) }, 403},
		{"forged local host", func(r *http.Request) { r.Host = accessListen; r.Header.Set("X-Forwarded-Host", r.Host) }, 403},
		{"wrong forwarded host", func(r *http.Request) { r.Header.Set("X-Forwarded-Host", "sprout.test") }, 403},
		{"scheme", func(r *http.Request) { r.Header.Set("X-Forwarded-Proto", "http") }, 403},
		{"chain", func(r *http.Request) { r.Header.Set("X-Forwarded-For", "198.51.100.8, 192.168.1.22") }, 403},
		{"zone", func(r *http.Request) { r.Header.Set("X-Forwarded-For", "fe80::1%en0") }, 403},
		{"extra proxy header", func(r *http.Request) { r.Header.Set("X-Forwarded-Port", "8443") }, 403},
		{"other origin", func(r *http.Request) { r.Header.Set("Origin", lanSite) }, 403},
		{"private hop origin", func(r *http.Request) { r.Header.Set("Origin", "http://"+accessListen) }, 403},
		{"wrong scheme", func(r *http.Request) { r.Header.Set("Origin", "http://"+r.Host) }, 403},
		{"empty origin", func(r *http.Request) { r.Header.Set("Origin", "") }, 403},
		{"same site", func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "same-site") }, 403},
		{"cross site", func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") }, 403},
		{"duplicate bearer", func(r *http.Request) { r.Header.Add("Authorization", "Bearer "+testBearer) }, 401},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := forwardedRequest("GET", path, nil)
			r.Header.Set("Authorization", "Bearer "+testBearer)
			if tc.change != nil {
				tc.change(r)
			}
			checkAccess(t, h, r, tc.want)
		})
	}
	for _, name := range []string{"X-Forwarded-For", "X-Forwarded-Host", "X-Forwarded-Proto", "Origin", "Sec-Fetch-Site"} {
		for _, change := range []string{"duplicate", "omit"} {
			t.Run(change+" "+name, func(t *testing.T) {
				r := forwardedRequest("GET", path, nil)
				r.Header.Set("Authorization", "Bearer "+testBearer)
				r.Header.Set("Origin", publicSite)
				r.Header.Set("Sec-Fetch-Site", "same-origin")
				want := 403
				if change == "duplicate" {
					r.Header.Add(name, r.Header.Get(name))
				} else {
					r.Header.Del(name)
					if name == "Origin" || name == "Sec-Fetch-Site" {
						want = 200
					}
				}
				checkAccess(t, h, r, want)
			})
		}
	}
	for _, tc := range []struct {
		ip   string
		want int
	}{
		{"192.168.1.1", 200}, {"::ffff:192.168.1.1", 200}, {"fd12::8", 200}, {"192.168.30.7", 403}, {"198.51.100.5", 403}, {"127.0.0.1", 403},
	} {
		r := forwardedRequest("GET", path, nil)
		r.Host = "sprout.test"
		r.Header.Set("X-Forwarded-Host", r.Host)
		r.Header.Set("Origin", lanSite)
		r.Header.Set("X-Forwarded-For", tc.ip)
		if tc.want == 403 {
			r.Header.Set("Authorization", "Bearer "+testBearer)
			r.AddCookie(&http.Cookie{Name: accessCookie, Value: migratedCookie})
		}
		checkAccess(t, h, r, tc.want)
	}
}

func TestAccessDirectLAN(t *testing.T) {
	for _, tc := range []struct {
		host, header      string
		enabled, disabled int
	}{
		{accessListen, "", 200, 200}, {"sprout.test:8443", "", 403, 403}, {"sprout.test", "", 403, 403},
		{accessListen, "X-Forwarded-For", 403, 200}, {accessListen, "X-Forwarded-Host", 403, 200},
		{accessListen, "X-Forwarded-Proto", 403, 200}, {accessListen, "Forwarded", 403, 200},
	} {
		for _, a := range []*ExternalAccess{nil, accessFixture()} {
			r := httptest.NewRequest("GET", "/healthz", nil)
			r.RemoteAddr = "192.168.1.12:12345"
			r.Host = tc.host
			if tc.header != "" {
				r.Header.Set(tc.header, "192.168.1.4")
			}
			want := tc.enabled
			if a == nil {
				want = tc.disabled
			}
			checkAccess(t, Protect(accessListen, a, New(nil, Config{ListenAddress: accessListen})), r, want)
		}
	}
}

func TestAccessCoversWholeListener(t *testing.T) {
	assets, err := webassets.Files()
	if err != nil {
		t.Fatal(err)
	}
	h := Protect(accessListen, accessFixture(), ResetHandler(testReset{}, New(nil, Config{ListenAddress: accessListen, Assets: assets}), nil, nil))
	for _, route := range []string{
		"GET /", "GET /index.html", "GET /favicon.svg", "GET /assets/unknown", "GET /healthz", "GET /api/v1/server/https", "GET /certificate/sprout-ca.cer", "GET /api", "GET /api/v1/apps/style",
		"GET /api/v1/server", "POST /api/v1/server/reset", "GET /api/v1/server/reset/events", "GET /api/v1/sessions/events",
		"GET /api/v1/sessions/chat-1/voice/calls/main/stream", "GET /api/v1/ios/installations/id/browser-bridge",
		"GET /api/v1/sessions/chat-1/speech/transcriptions/stream", "GET /api/v1/sessions/chat-1/browser-runs/test/stream",
		"POST /api/v1/uploads", "GET /api/v1/fs/raw/item", "GET /_sign-in.html", "OPTIONS /healthz", "HEAD /",
	} {
		method, path, _ := strings.Cut(route, " ")
		r := forwardedRequest(method, path, nil)
		r.Header.Set("If-None-Match", "*")
		w := checkAccess(t, h, r, 401)
		if w.Header().Get("WWW-Authenticate") != `Bearer realm="Sprout"` || w.Header().Get("Cache-Control") != "no-store" {
			t.Error("missing private challenge")
		}
	}
	for _, path := range []string{"/_sign-in.html", "/sign-in.html", "/%5fsign-in.html"} {
		r := forwardedRequest("GET", path, nil)
		r.Header.Set("Authorization", "Bearer "+testBearer)
		checkAccess(t, h, r, 404)
	}
}

func accessForm(body string) *http.Request {
	r := forwardedRequest("POST", accessPath, strings.NewReader(body))
	r.Header.Set("Origin", publicSite)
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return r
}

func TestAccessForm(t *testing.T) {
	h := Protect(accessListen, accessFixture(), http.NotFoundHandler())
	for _, tc := range []struct {
		name, body, header, value string
		want                      int
	}{
		{"valid", "token=" + testBearer, "", "", 303},
		{"missing origin", "token=" + testBearer, "Origin", "", 403},
		{"foreign origin", "token=" + testBearer, "Origin", "https://other.test", 403},
		{"cross site", "token=" + testBearer, "Sec-Fetch-Site", "cross-site", 403},
		{"JSON", "{}", "Content-Type", "application/json", 415},
		{"duplicate", "token=wrong&token=" + testBearer, "", "", 400},
		{"too large", "token=" + strings.Repeat("a", 2049), "", "", 400},
		{"wrong", "token=not-the-token", "", "", 401},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := accessForm(tc.body)
			if tc.header != "" {
				r.Header.Del(tc.header)
				if tc.value != "" {
					r.Header.Set(tc.header, tc.value)
				}
			}
			w := checkAccess(t, h, r, tc.want)
			if strings.Contains(w.Body.String(), tc.body) || strings.Contains(w.Body.String(), "not-the-token") {
				t.Fatal("form leaked input")
			}
			if tc.want == 401 && (!strings.Contains(w.Body.String(), "访问令牌不正确，请重新输入") || !strings.Contains(w.Body.String(), `aria-invalid="true"`)) {
				t.Fatal("missing login error")
			}
			if tc.want != 303 && len(w.Result().Cookies()) != 0 {
				t.Fatal("failed login issued cookie")
			}
		})
	}
	checkAccess(t, h, forwardedRequest("GET", accessPath, nil), 405)
	r := accessForm("token=" + testBearer)
	r.URL.RawQuery = "token=" + testBearer
	checkAccess(t, h, r, 400)
}

func TestAccessSessionsAndCredentialRemoval(t *testing.T) {
	a := accessFixture()
	h := Protect(accessListen, a, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "other=kept" || r.Header.Get(installationTokenHeader) != "fixture" ||
			r.Header.Get("X-Forwarded-Host") != "" || r.Header.Get("X-Forwarded-For") != "" || r.Header.Get("X-Forwarded-Proto") != "" {
			t.Error("invalid downstream headers")
		}
		w.WriteHeader(200)
	}))
	for _, tc := range []struct {
		name, cookie, bearer string
		elapsed              int64
		want                 int
		renew                bool
	}{
		{"migrated", migratedCookie, "", 0, 200, false},
		{"still fresh", migratedCookie, "", 299, 200, false},
		{"five minutes", migratedCookie, "", 300, 200, true},
		{"last second", migratedCookie, "", 43199, 200, true},
		{"expired", migratedCookie, "", 43200, 401, false},
		{"tampered", migratedCookie + "x", "", 0, 401, false},
		{"bearer", "", "Bearer " + testBearer, 0, 200, false},
		{"bad bearer", "", "Bearer incorrect", 0, 401, false},
		{"basic", "", "Basic " + testBearer, 0, 401, false},
		{"bearer and expired", migratedCookie, "Bearer " + testBearer, 43200, 200, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a.now = func() time.Time { return time.Unix(1800000000+tc.elapsed, 0) }
			r := forwardedRequest("GET", "/api/v1/apps/style", nil)
			r.Header.Set(installationTokenHeader, "fixture")
			if tc.bearer != "" {
				r.Header.Set("Authorization", tc.bearer)
			}
			if tc.cookie != "" {
				r.AddCookie(&http.Cookie{Name: accessCookie, Value: tc.cookie})
			}
			r.AddCookie(&http.Cookie{Name: "other", Value: "kept"})
			cookies := checkAccess(t, h, r, tc.want).Result().Cookies()
			if (len(cookies) == 1) != tc.renew || tc.renew && !cookies[0].Expires.Equal(a.now().Add(12*time.Hour)) {
				t.Fatal("incorrect renewal")
			}
		})
	}
	assets, err := webassets.Files()
	if err != nil {
		t.Fatal(err)
	}
	r := forwardedRequest("GET", "/", nil)
	r.Header.Set("Accept", "text/html")
	r.Header.Set("Authorization", "Bearer "+testBearer)
	w := checkAccess(t, Protect(accessListen, accessFixture(), New(nil, Config{ListenAddress: accessListen, Assets: assets})), r, 200)
	if cookies := w.Result().Cookies(); len(cookies) != 1 || cookies[0].Value != migratedCookie {
		t.Fatal("browser bearer did not produce the original session format")
	}
}

func TestAccessConcurrentLoginLimit(t *testing.T) {
	h := Protect(accessListen, accessFixture(), http.NotFoundHandler())
	const attempts = 24
	codes := make(chan int, attempts)
	for range attempts {
		go func() {
			w := httptest.NewRecorder()
			h.ServeHTTP(w, accessForm("token=wrong"))
			codes <- w.Code
		}()
	}
	var rejected, limited int
	for range attempts {
		switch <-codes {
		case 401:
			rejected++
		case 429:
			limited++
		}
	}
	if rejected != loginLimit || limited != attempts-loginLimit {
		t.Fatalf("concurrent failures %d, throttled %d", rejected, limited)
	}
}

func TestAccessLimit(t *testing.T) {
	a := accessFixture()
	h := Protect(accessListen, a, New(nil, Config{ListenAddress: accessListen}))
	for range loginLimit {
		checkAccess(t, h, accessForm("token=wrong"), 401)
	}
	if checkAccess(t, h, accessForm("token="+testBearer), 429).Header().Get("Retry-After") == "" {
		t.Fatal("no retry interval")
	}
	for _, kind := range []string{"cookie", "bearer", "wrong bearer"} {
		r := forwardedRequest("GET", "/healthz", nil)
		want := 200
		switch kind {
		case "cookie":
			r.AddCookie(&http.Cookie{Name: accessCookie, Value: migratedCookie})
		case "bearer":
			r.Header.Set("Authorization", "Bearer "+testBearer)
		default:
			r.Header.Set("Authorization", "Bearer wrong")
			want = 429
		}
		checkAccess(t, h, r, want)
	}
	other := accessForm("token=" + testBearer)
	other.Header.Set("X-Forwarded-For", "198.51.100.10")
	checkAccess(t, h, other, 303)
	a.now = func() time.Time { return time.Unix(1800000060, 0) }
	checkAccess(t, h, accessForm("token="+testBearer), 303)
	for i := 0; i < maxLoginClients+10; i++ {
		a.failures.allow(netip.MustParseAddr(fmt.Sprintf("fd00::%x", i+1)), a.now(), false)
	}
	if len(a.failures.clients) > maxLoginClients {
		t.Fatal("unbounded login history")
	}
}

func TestDirectHTTPSHostAndOrigin(t *testing.T) {
	handler := Protect("192.168.1.6:443", nil, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(204)
	}))
	for _, tc := range []struct {
		host, origin string
		want         int
	}{
		{"192.168.1.6", "https://192.168.1.6", 204},
		{"192.168.1.6:443", "https://192.168.1.6:443", 204},
		{"192.168.1.6", "http://192.168.1.6", 403},
		{"192.168.1.6:444", "https://192.168.1.6:444", 403},
		{"bad.invalid", "https://bad.invalid", 403},
		{"192.168.1.6", "https://bad.invalid", 403},
		{"192.168.1.6", "", 403},
	} {
		r := httptest.NewRequest("GET", "https://"+tc.host+"/api/v1/server/https", nil)
		r.Header.Set("Origin", tc.origin)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != tc.want {
			t.Error(tc, w.Code)
		}
	}
}
