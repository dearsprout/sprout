package chromium

import (
	addresscheck "github.com/dearsprout/sprout/internal/shared/network"

	browsercontract "github.com/dearsprout/sprout/internal/capabilities/browser/contract"

	"context"
	"errors"
	"fmt"

	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/netip"
	"net/url"
	"strings"
	"time"
)

// The browser uses this loopback-only proxy for URL loads, including redirects
// and subresources. Resolve here and dial the validated address, not the name.
type egress struct {
	route      addresscheck.Route
	testTarget string
	testHosts  map[string]string
	resolver   *net.Resolver
	scope      *proxyScope
}

func browserResolver(dns netip.AddrPort) *net.Resolver {
	if !dns.IsValid() {
		return net.DefaultResolver
	}
	var dialer net.Dialer
	return &net.Resolver{
		PreferGo:     true,
		StrictErrors: true,
		Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return dialer.DialContext(ctx, network, dns.String())
		},
	}
}

func (e egress) validateURL(ctx context.Context, raw string) error {
	u, err := url.Parse(raw)
	if err != nil || len(raw) > 4096 || !e.allowedURL(u) {
		return browsercontract.ErrBlocked
	}
	if u.Host == e.testTarget || (u.Scheme == "http" && e.testHosts[net.JoinHostPort(u.Hostname(), "80")] != "") {
		return nil
	}
	if e.testTarget != "" || len(e.testHosts) > 0 {
		return browsercontract.ErrBlocked
	}
	if e.route != nil && e.resolver == nil {
		return e.route.ValidateHost(ctx, u.Hostname())
	}
	_, err = e.addresses(ctx, u.Hostname())
	return err
}

func (e egress) allowedURL(u *url.URL) bool {
	if u.Hostname() == "" || u.User != nil || u.Opaque != "" {
		return false
	}
	port := u.Port()
	switch u.Scheme {
	case "http":
		return port == "" || port == "80" || u.Host == e.testTarget
	case "https":
		return port == "" || port == "443"
	default:
		return false
	}
}

func (e egress) dial(ctx context.Context, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, browsercontract.ErrBlocked
	}
	dialer := net.Dialer{Timeout: 4 * time.Second}
	if endpoint := e.testHosts[address]; endpoint != "" {
		return dialer.DialContext(ctx, "tcp", endpoint)
	}
	if address == e.testTarget {
		return dialer.DialContext(ctx, "tcp", address)
	}
	if e.testTarget != "" || len(e.testHosts) > 0 {
		return nil, browsercontract.ErrBlocked
	}
	if port != "80" && port != "443" {
		return nil, browsercontract.ErrBlocked
	}
	if e.route != nil && e.resolver == nil {
		return e.route.DialContext(ctx, "tcp", address)
	}
	addresses, err := e.addresses(ctx, host)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	for _, ip := range addresses {
		var conn net.Conn
		conn, err = dialer.DialContext(ctx, "tcp", net.JoinHostPort(ip.String(), port))
		if err == nil {
			return conn, nil
		}
	}
	return nil, err
}

func publicAddress(ip netip.Addr) bool { return addresscheck.PublicAddress(ip) }

func (e egress) addresses(ctx context.Context, host string) ([]netip.Addr, error) {
	var addresses []netip.Addr
	if ip, err := netip.ParseAddr(host); err == nil {
		addresses = []netip.Addr{ip}
	} else {
		host = strings.ToLower(strings.TrimSuffix(host, "."))
		if !validHostname(host) {
			return nil, browsercontract.ErrBlocked
		}
		ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
		defer cancel()
		addresses, err = e.resolver.LookupNetIP(ctx, "ip", host+".")
		if err != nil || len(addresses) == 0 {
			return nil, fmt.Errorf("resolve browser destination: %w", browsercontract.ErrNetworkUnavailable)
		}
	}
	local, err := net.InterfaceAddrs()
	if err != nil {
		return nil, fmt.Errorf("check local network addresses: %w", browsercontract.ErrNetworkUnavailable)
	}
	for _, address := range addresses {
		if !publicAddress(address) {
			return nil, browsercontract.ErrBlocked
		}
		for _, iface := range local {
			ip, _, _ := strings.Cut(iface.String(), "/")
			parsed, err := netip.ParseAddr(ip)
			if err == nil && address.Unmap() == parsed.Unmap() {
				return nil, browsercontract.ErrBlocked
			}
		}
	}
	return addresses, nil
}

func validHostname(host string) bool {
	if len(host) > 253 || !strings.Contains(host, ".") {
		return false
	}
	for _, suffix := range []string{".localhost", ".local", ".internal", ".lan", ".home.arpa"} {
		if strings.HasSuffix(host, suffix) || host == suffix[1:] {
			return false
		}
	}
	for label := range strings.SplitSeq(host, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, char := range label {
			if !(char >= 'a' && char <= 'z' || char >= '0' && char <= '9' || char == '-') {
				return false
			}
		}
	}
	return true
}

func (e egress) start(ctx context.Context) (string, func(), error) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return "", nil, err
	}
	transport := &http.Transport{
		DialContext: func(ctx context.Context, _, address string) (net.Conn, error) {
			return e.scope.dial(ctx, "http", address, e.dial)
		},
		MaxIdleConns:          8,
		MaxConnsPerHost:       8,
		IdleConnTimeout:       20 * time.Second,
		ResponseHeaderTimeout: 15 * time.Second,
	}
	forward := &httputil.ReverseProxy{
		Transport: transport,
		Rewrite: func(r *httputil.ProxyRequest) {
			r.Out.Host = r.In.URL.Host
		},
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, err error) {
			if errors.Is(err, browsercontract.ErrBlocked) {
				http.Error(w, "Destination blocked", http.StatusForbidden)
				return
			}
			http.Error(w, "Destination unavailable", http.StatusBadGateway)
		},
	}
	ctx, cancel := context.WithCancel(ctx)
	admission := newProxyAdmission(256, 256)
	server := &http.Server{
		BaseContext:       func(net.Listener) context.Context { return ctx },
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       20 * time.Second,
		MaxHeaderBytes:    32 << 10,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			wait, stopWait := context.WithTimeout(r.Context(), 10*time.Second)
			release, err := admission.acquire(wait, e.scope.revocation())
			stopWait()
			if err != nil {
				if errors.Is(err, browsercontract.ErrBlocked) {
					http.Error(w, "Destination scope revoked", http.StatusForbidden)
				} else if r.Context().Err() == nil {
					w.Header().Set("Retry-After", "1")
					http.Error(w, "Browser network capacity wait exceeded", http.StatusServiceUnavailable)
				}
				return
			}
			defer release()
			if r.Method == http.MethodConnect {
				e.tunnel(ctx, w, r)
				return
			}
			if r.URL.Scheme != "http" || !e.allowedURL(r.URL) || r.Header.Get("Upgrade") != "" {
				http.Error(w, "Unsupported proxy request", http.StatusForbidden)
				return
			}
			if !e.scope.allows("http", r.URL.Host) {
				http.Error(w, "Destination blocked", http.StatusForbidden)
				return
			}
			forward.ServeHTTP(w, r)
		}),
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = server.Serve(listener)
	}()
	return listener.Addr().String(), func() {
		e.scope.close()
		cancel()
		_ = server.Close()
		<-done
		transport.CloseIdleConnections()
	}, nil
}

func (e egress) tunnel(ctx context.Context, w http.ResponseWriter, r *http.Request) {
	if r.URL.Host != r.Host || !strings.HasSuffix(r.Host, ":443") {
		http.Error(w, "Destination blocked", http.StatusForbidden)
		return
	}
	upstream, err := e.scope.dial(r.Context(), "https", r.Host, e.dial)
	if err != nil {
		http.Error(w, "Destination unavailable", http.StatusForbidden)
		return
	}
	defer upstream.Close()
	conn, rw, err := http.NewResponseController(w).Hijack()
	if err != nil {
		return
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() {
		_ = conn.Close()
		_ = upstream.Close()
	})
	defer stop()
	_ = conn.SetDeadline(time.Now().Add(3 * time.Minute))
	_ = upstream.SetDeadline(time.Now().Add(3 * time.Minute))
	if _, err := fmt.Fprint(rw, "HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil || rw.Flush() != nil {
		return
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = io.Copy(upstream, rw)
		_ = upstream.Close()
	}()
	_, _ = io.Copy(conn, upstream)
	_ = conn.Close()
	<-done
}
