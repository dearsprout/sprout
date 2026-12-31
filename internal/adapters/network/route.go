// Package network owns explicitly configured outbound routes. Proxy mode delegates
// destination resolution and address isolation to the operator's trusted proxy.
package network

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	contract "github.com/dearsprout/sprout/internal/shared/network"
	"golang.org/x/net/proxy"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

var (
	ErrAddressBlocked = contract.ErrAddressBlocked
	ErrDNS            = contract.ErrDNS
	ErrProxy          = contract.ErrProxy
)

type Config struct{ Mode, ProxyURL, DNS string }
type Route struct {
	config Config
	proxy  *url.URL
	lookup func(context.Context, string, string) ([]netip.Addr, error)
	// public finds real addresses when the system resolver answers with a local
	// proxy's virtual ones. Unset when the DNS server is configured explicitly.
	public func(context.Context, string, string) ([]netip.Addr, error)
}

func New(c Config) (*Route, error) {
	if c.Mode == "" {
		c.Mode = "direct"
	}
	if c.DNS == "" {
		c.DNS = "system"
	}
	r := &Route{config: c, lookup: net.DefaultResolver.LookupNetIP}
	if c.Mode != "direct" && c.Mode != "proxy" {
		return nil, errors.New("SPROUT_NETWORK_MODE must be direct or proxy")
	}
	if c.Mode == "proxy" {
		if c.DNS != "system" {
			return nil, errors.New("proxy mode delegates DNS to the proxy; omit SPROUT_NETWORK_DNS")
		}
		u, err := url.Parse(c.ProxyURL)
		if err != nil || u.Hostname() == "" || u.Port() == "" || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || (u.Scheme != "http" && u.Scheme != "https" && u.Scheme != "socks5h") {
			return nil, errors.New("SPROUT_NETWORK_PROXY must be an explicit http, https or socks5h proxy URL with a port")
		}
		port, err := strconv.Atoi(u.Port())
		if err != nil || port < 1 || port > 65535 {
			return nil, errors.New("invalid outbound proxy port")
		}
		r.proxy = u
		return r, nil
	}
	if c.ProxyURL != "" {
		return nil, errors.New("SPROUT_NETWORK_PROXY requires explicit proxy mode")
	}
	switch c.DNS {
	case "system":
		r.public = cloudflareLookup
	case "cloudflare":
		r.lookup = cloudflareLookup
	default:
		addr, err := netip.ParseAddrPort(c.DNS)
		if err != nil {
			ip, e := netip.ParseAddr(c.DNS)
			if e != nil {
				return nil, errors.New("SPROUT_NETWORK_DNS must be system, cloudflare or a DNS IP with optional port")
			}
			addr = netip.AddrPortFrom(ip, 53)
		}
		if !addr.Addr().IsValid() || addr.Addr().IsUnspecified() || addr.Addr().IsMulticast() || addr.Port() == 0 {
			return nil, errors.New("invalid outbound DNS address")
		}
		resolver := &net.Resolver{PreferGo: true, StrictErrors: true, Dial: func(ctx context.Context, n, _ string) (net.Conn, error) {
			return (&net.Dialer{Timeout: 4 * time.Second}).DialContext(ctx, n, addr.String())
		}}
		r.lookup = resolver.LookupNetIP
	}
	return r, nil
}

var virtualRanges = []netip.Prefix{netip.MustParsePrefix("198.18.0.0/15"), netip.MustParsePrefix("2001:2::/48")}

// virtualAnswer reports whether every address is a placeholder handed out by a
// proxy in fake-IP mode. These ranges are reserved and never host a service.
func virtualAnswer(ips []netip.Addr) bool {
	for _, ip := range ips {
		if !slices.ContainsFunc(virtualRanges, func(p netip.Prefix) bool { return p.Contains(ip.Unmap()) }) {
			return false
		}
	}
	return len(ips) > 0
}

// addresses returns only checked public addresses, whichever resolver answered.
func (r *Route) addresses(ctx context.Context, host string) ([]netip.Addr, error) {
	if !contract.ValidHost(host) {
		return nil, ErrAddressBlocked
	}
	var ips []netip.Addr
	if ip, err := netip.ParseAddr(host); err == nil {
		ips = []netip.Addr{ip}
	} else {
		name := strings.TrimSuffix(host, ".") + "."
		var err error
		ips, err = r.lookup(ctx, "ip", name)
		if err == nil && r.public != nil && virtualAnswer(ips) {
			ips, err = r.public(ctx, "ip", name)
		}
		if err != nil || len(ips) == 0 || len(ips) > 32 {
			return nil, ErrDNS
		}
	}
	local, err := net.InterfaceAddrs()
	if err != nil {
		return nil, ErrDNS
	}
	for _, ip := range ips {
		if !contract.PublicAddress(ip) {
			return nil, ErrAddressBlocked
		}
		for _, own := range local {
			p, e := netip.ParsePrefix(own.String())
			if e == nil && p.Addr().Unmap() == ip.Unmap() {
				return nil, ErrAddressBlocked
			}
		}
	}
	return ips, nil
}
func (r *Route) ValidateHost(ctx context.Context, host string) error {
	if !contract.ValidHost(host) {
		return ErrAddressBlocked
	}
	if r.proxy != nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	_, err := r.addresses(ctx, host)
	return err
}
func (r *Route) DialContext(ctx context.Context, _, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil || (port != "80" && port != "443") || !contract.ValidHost(host) {
		return nil, ErrAddressBlocked
	}
	return r.dialPublic(ctx, address, host, port)
}

// DialMail keeps mail ports out of the public web dialer.
func (r *Route) DialMail(ctx context.Context, _, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil || (port != "993" && port != "465" && port != "587") || !contract.ValidHost(host) {
		return nil, ErrAddressBlocked
	}
	return r.dialPublic(ctx, address, host, port)
}

// DialAssistantMail allows a user-selected TLS/STARTTLS port only for the
// assistant mailbox. Keep the web and preset connector port lists closed.
func (r *Route) DialAssistantMail(ctx context.Context, _ string, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	n, e := strconv.ParseUint(port, 10, 16)
	if err != nil || e != nil || n == 0 || !contract.ValidHost(host) {
		return nil, ErrAddressBlocked
	}
	return r.dialPublic(ctx, address, host, port)
}

func (r *Route) dialPublic(ctx context.Context, address, host, port string) (net.Conn, error) {
	if r.proxy != nil {
		return r.proxyDial(ctx, address)
	}
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	ips, err := r.addresses(ctx, host)
	if err != nil {
		return nil, err
	}
	for _, ip := range ips {
		conn, e := (&net.Dialer{Timeout: 4 * time.Second}).DialContext(ctx, "tcp", net.JoinHostPort(ip.String(), port))
		if e == nil {
			return conn, nil
		}
		err = e
	}
	return nil, err
}

// EndpointTransport is for an administrator-configured service endpoint, never a
// model-selected URL. Speech services may use explicit private endpoints.
func (r *Route) EndpointTransport(endpoint *url.URL) *http.Transport {
	host := endpoint.Hostname()
	port := endpoint.Port()
	if port == "" {
		if endpoint.Scheme == "https" {
			port = "443"
		} else {
			port = "80"
		}
	}
	expected := net.JoinHostPort(host, port)
	return &http.Transport{Proxy: nil, TLSHandshakeTimeout: 5 * time.Second, ResponseHeaderTimeout: 20 * time.Second, DialContext: func(ctx context.Context, n, address string) (net.Conn, error) {
		if address != expected {
			return nil, ErrAddressBlocked
		}
		if r.proxy != nil {
			return r.proxyDial(ctx, address)
		}
		if _, e := netip.ParseAddr(host); e == nil {
			return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, n, address)
		}
		ips, err := r.lookup(ctx, "ip", host)
		if err != nil {
			return nil, ErrDNS
		}
		for _, ip := range ips {
			conn, e := (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, n, net.JoinHostPort(ip.String(), port))
			if e == nil {
				return conn, nil
			}
			err = e
		}
		if err == nil {
			err = ErrDNS
		}
		return nil, err
	}}
}

type bufferedConn struct {
	net.Conn
	reader *bufio.Reader
}

func (c *bufferedConn) Read(p []byte) (int, error) { return c.reader.Read(p) }
func (r *Route) proxyDial(ctx context.Context, address string) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	u := *r.proxy
	if u.Scheme == "socks5h" {
		u.Scheme = "socks5"
		d, err := proxy.FromURL(&u, &net.Dialer{Timeout: 5 * time.Second})
		if err != nil {
			return nil, ErrProxy
		}
		cd, ok := d.(proxy.ContextDialer)
		if !ok {
			return nil, ErrProxy
		}
		conn, err := cd.DialContext(ctx, "tcp", address)
		if err != nil {
			return nil, ErrProxy
		}
		return conn, nil
	}
	var conn net.Conn
	var err error
	if u.Scheme == "https" {
		d := tls.Dialer{NetDialer: &net.Dialer{Timeout: 5 * time.Second}, Config: &tls.Config{MinVersion: tls.VersionTLS12, ServerName: u.Hostname()}}
		conn, err = d.DialContext(ctx, "tcp", u.Host)
	} else {
		conn, err = (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, "tcp", u.Host)
	}
	if err != nil {
		return nil, ErrProxy
	}
	ok := false
	defer func() {
		if !ok {
			conn.Close()
		}
	}()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	deadline, _ := ctx.Deadline()
	conn.SetDeadline(deadline)
	req := &http.Request{Method: http.MethodConnect, URL: &url.URL{Opaque: address}, Host: address, Header: make(http.Header)}
	if u.User != nil {
		password, _ := u.User.Password()
		req.Header.Set("Proxy-Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(u.User.Username()+":"+password)))
	}
	if req.Write(conn) != nil {
		return nil, ErrProxy
	}
	reader := bufio.NewReaderSize(conn, 16<<10)
	response, err := http.ReadResponse(reader, req)
	if err != nil || response.StatusCode != http.StatusOK {
		return nil, ErrProxy
	}
	if !stop() || ctx.Err() != nil {
		return nil, ErrProxy
	}
	conn.SetDeadline(time.Time{})
	ok = true
	return &bufferedConn{conn, reader}, nil
}
func (c Config) String() string {
	return fmt.Sprintf("mode=%s dns=%s proxyConfigured=%t", c.Mode, c.DNS, c.ProxyURL != "")
}
