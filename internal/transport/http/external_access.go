package http

import (
	"context"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"
)

// ExternalAccess is assembled once per public listener, outside runtime resets.
type ExternalAccess struct {
	DirectAuth              bool
	PublicOrigin, LANOrigin string
	TrustedProxies          []netip.Addr
	LANCIDRs                []netip.Prefix
	ReadDigest              func() ([32]byte, error)
	SessionKey              [32]byte

	failures loginFailures
	now      func() time.Time
}

// Only the listener can attach the verified HTTPS origin. Do not simulate TLS
// on the private hop or consult forwarding headers from application handlers.
type verifiedOriginKey struct{}

func verifiedOrigin(r *http.Request) string {
	origin, _ := r.Context().Value(verifiedOriginKey{}).(string)
	return origin
}

func allowedRequestHost(r *http.Request, listen string) bool {
	if origin := verifiedOrigin(r); origin != "" {
		return strings.EqualFold("https://"+r.Host, origin)
	}
	return allowedHost(r.Host, listen, r.TLS != nil)
}

func singleHeader(r *http.Request, name string) (string, bool) {
	values := r.Header.Values(name)
	if len(values) != 1 || values[0] == "" {
		return "", false
	}
	return values[0], true
}

func (a *ExternalAccess) incoming(r *http.Request) (*http.Request, netip.Addr, bool) {
	peer, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil || peer.Addr().Zone() != "" {
		return nil, netip.Addr{}, false
	}
	proxy := slices.Contains(a.TrustedProxies, peer.Addr().Unmap())
	for name := range r.Header {
		name = strings.ToLower(name)
		if name == "forwarded" || strings.HasPrefix(name, "x-forwarded-") &&
			(!proxy || name != "x-forwarded-for" && name != "x-forwarded-host" && name != "x-forwarded-proto") {
			return nil, netip.Addr{}, false
		}
	}
	origin := "https://" + r.Host
	public := a.PublicOrigin != "" && strings.EqualFold(origin, a.PublicOrigin)
	lan := a.LANOrigin != "" && strings.EqualFold(origin, a.LANOrigin)
	if !proxy {
		return r, peer.Addr().Unmap(), !public && !lan
	}
	// A trusted TCP peer must always speak the forwarding protocol, even if
	// the request Host happens to be exactly our own listening address.
	host, hostOK := singleHeader(r, "X-Forwarded-Host")
	proto, protoOK := singleHeader(r, "X-Forwarded-Proto")
	client, clientOK := singleHeader(r, "X-Forwarded-For")
	ip, err := netip.ParseAddr(client)
	if !hostOK || !strings.EqualFold(host, r.Host) || !protoOK || proto != "https" ||
		!clientOK || err != nil || ip.Zone() != "" {
		return nil, netip.Addr{}, false
	}
	ip = ip.Unmap()
	switch {
	case public:
		origin = a.PublicOrigin
	case lan && slices.ContainsFunc(a.LANCIDRs, func(p netip.Prefix) bool { return p.Contains(ip) }):
		origin = a.LANOrigin
	default:
		return nil, netip.Addr{}, false
	}
	return r.WithContext(context.WithValue(r.Context(), verifiedOriginKey{}, origin)), ip, true
}

// Protect encloses ResetHandler, the generation gate, all APIs and static files.
// Leave the writer intact for flushing streams and hijacking WebSockets.
func Protect(listen string, access *ExternalAccess, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "no-store")
		var client netip.Addr
		if access != nil {
			var ok bool
			r, client, ok = access.incoming(r)
			if !ok {
				writeError(w, 403, "unexpected forwarding headers or host")
				return
			}
		}
		if !allowedRequestHost(r, listen) || !sameOrigin(r) {
			writeError(w, 403, "unexpected request origin")
			return
		}
		if access != nil {
			verified := verifiedOrigin(r)
			needsAuth := (access.PublicOrigin != "" && verified == access.PublicOrigin) || (access.DirectAuth && verified == "")
			isPublicCert := verified == "" && r.Method == http.MethodGet && r.URL.Path == "/certificate/sprout-ca.cer"
			if needsAuth && !isPublicCert && !access.authorize(w, r, client) {
				return
			}
			for _, name := range []string{"Authorization", "X-Forwarded-For", "X-Forwarded-Host", "X-Forwarded-Proto", "X-Real-IP", "Via"} {
				r.Header.Del(name)
			}
			removeAccessCookie(r)
		}
		next.ServeHTTP(w, r)
	})
}

func (a *ExternalAccess) authorize(w http.ResponseWriter, r *http.Request, client netip.Addr) bool {
	// Read one snapshot per request. Rotation invalidates both authentication
	// methods immediately and a missing or unsafe digest fails closed.
	digest, err := a.ReadDigest()
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, statusCodes[http.StatusServiceUnavailable])
		return false
	}
	now := time.Now()
	if a.now != nil {
		now = a.now()
	}
	auth := wanAccess{digest: digest, sessionKey: a.SessionKey}
	if r.URL.Path == accessPath {
		auth.exchange(w, r, now, client, &a.failures)
		return false
	}
	if auth.authorized(w, r, now) {
		return true
	}
	if len(r.Header.Values("Authorization")) != 0 && !a.failures.allow(client, now, false) {
		rejectLogin(w)
		return false
	}
	if initialPage(r) {
		writeAccessPage(w, http.StatusOK)
		return false
	}
	w.Header().Set("WWW-Authenticate", `Bearer realm="Sprout"`)
	writeError(w, http.StatusUnauthorized, statusCodes[http.StatusUnauthorized])
	return false
}

const (
	loginLimit      = 5
	loginWindow     = time.Minute
	maxLoginClients = 4096
)

type loginAttempt struct {
	until time.Time
	count int
}

type loginFailures struct {
	mu      sync.Mutex
	clients map[netip.Addr]loginAttempt
}

// allow accounts for a submitted credential atomically, including concurrent
// attempts. Valid sessions and valid Bearers bypass the limiter entirely.
func (f *loginFailures) allow(client netip.Addr, now time.Time, valid bool) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	entry := f.clients[client]
	if !now.Before(entry.until) {
		entry = loginAttempt{until: now.Add(loginWindow)}
	}
	if entry.count >= loginLimit {
		return false
	}
	if valid {
		delete(f.clients, client)
		return true
	}
	if f.clients == nil {
		f.clients = make(map[netip.Addr]loginAttempt)
	}
	if _, exists := f.clients[client]; !exists && len(f.clients) >= maxLoginClients {
		for ip := range f.clients {
			delete(f.clients, ip)
			break
		}
	}
	entry.count++
	f.clients[client] = entry
	return true
}

func rejectLogin(w http.ResponseWriter) {
	w.Header().Set("Retry-After", "60")
	writeError(w, http.StatusTooManyRequests, statusCodes[http.StatusTooManyRequests])
}
