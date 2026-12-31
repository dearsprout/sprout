package network

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
)

func TestProxyUsesDomainWithoutClientDNSAndRedactsFailures(t *testing.T) {
	var calls atomic.Int32
	p := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		calls.Add(1)
		if q.Method != "CONNECT" || q.Host != "www.example.com:443" {
			t.Errorf("request %s %s", q.Method, q.Host)
		}
		conn, rw, err := http.NewResponseController(w).Hijack()
		if err != nil {
			return
		}
		defer conn.Close()
		rw.WriteString("HTTP/1.1 200 Connection Established\r\n\r\nhello")
		rw.Flush()
		io.Copy(conn, rw)
	}))
	defer p.Close()
	r, err := New(Config{Mode: "proxy", ProxyURL: p.URL})
	if err != nil {
		t.Fatal(err)
	}
	r.lookup = func(context.Context, string, string) ([]netip.Addr, error) {
		t.Fatal("proxy route resolved destination locally")
		return nil, nil
	}
	c, err := r.DialContext(t.Context(), "tcp", "www.example.com:443")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	b := make([]byte, 5)
	if _, err := io.ReadFull(c, b); err != nil || string(b) != "hello" {
		t.Fatal(string(b), err)
	}
	for _, host := range []string{"127.0.0.1:443", "[::1]:443", "metadata.internal:443", "198.18.0.1:443"} {
		if _, err := r.DialContext(t.Context(), "tcp", host); !errors.Is(err, ErrAddressBlocked) {
			t.Fatal(host, err)
		}
	}
	if calls.Load() != 1 {
		t.Fatal("blocked request reached proxy")
	}
	denied := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) { http.Error(w, "secret upstream failure", 407) }))
	defer denied.Close()
	r, _ = New(Config{Mode: "proxy", ProxyURL: strings.Replace(denied.URL, "http://", "http://secret:password@", 1)})
	_, err = r.DialContext(t.Context(), "tcp", "www.example.com:443")
	if !errors.Is(err, ErrProxy) || strings.Contains(err.Error(), "secret") {
		t.Fatal(err)
	}
}
func TestDirectChecksAllDNSAnswersAndDoesNotFallback(t *testing.T) {
	for _, answers := range [][]netip.Addr{
		{netip.MustParseAddr("8.8.8.8"), netip.MustParseAddr("127.0.0.1")},
		{netip.MustParseAddr("198.18.0.1"), netip.MustParseAddr("8.8.8.8")},
		{netip.MustParseAddr("198.18.0.1"), netip.MustParseAddr("192.168.1.1")},
		{netip.MustParseAddr("8.8.8.8"), netip.MustParseAddr("::ffff:192.168.1.1")},
	} {
		r, _ := New(Config{})
		var calls int
		r.lookup = func(context.Context, string, string) ([]netip.Addr, error) { calls++; return answers, nil }
		r.public = func(context.Context, string, string) ([]netip.Addr, error) { calls++; return nil, nil }
		if _, err := r.DialContext(t.Context(), "tcp", "www.example.com:443"); !errors.Is(err, ErrAddressBlocked) || calls != 1 {
			t.Fatal(err, calls)
		}
	}
	r, _ := New(Config{})
	r.lookup = func(context.Context, string, string) ([]netip.Addr, error) { return nil, errors.New("failure") }
	if err := r.ValidateHost(t.Context(), "www.example.com"); !errors.Is(err, ErrDNS) {
		t.Fatal(err)
	}
}
func TestVirtualDNSAnswersUsePublicLookupAndStayChecked(t *testing.T) {
	virtual := []netip.Addr{netip.MustParseAddr("::ffff:198.18.0.52"), netip.MustParseAddr("2001:2::34")}
	real := []netip.Addr{netip.MustParseAddr("8.8.8.8")}
	for _, c := range []struct {
		dns, answer string
		err, want   error
	}{
		{answer: "8.8.8.8"},
		{answer: "192.168.1.1", want: ErrAddressBlocked},
		{answer: "127.0.0.1", want: ErrAddressBlocked},
		{answer: "198.18.0.1", want: ErrAddressBlocked},
		{answer: "8.8.8.8", err: errors.New("failure"), want: ErrDNS},
		{dns: "cloudflare", want: ErrAddressBlocked},
		{dns: "223.5.5.5", want: ErrAddressBlocked},
	} {
		r, err := New(Config{DNS: c.dns})
		if err != nil {
			t.Fatal(err)
		}
		r.lookup = func(context.Context, string, string) ([]netip.Addr, error) { return virtual, nil }
		if c.dns != "" {
			if r.public != nil {
				t.Fatal("explicit DNS gained a fallback")
			}
		} else {
			r.public = func(_ context.Context, _, host string) ([]netip.Addr, error) {
				if host != "www.example.com." {
					t.Fatal(host)
				}
				return []netip.Addr{netip.MustParseAddr(c.answer)}, c.err
			}
		}
		ips, err := r.addresses(t.Context(), "www.example.com")
		if !errors.Is(err, c.want) || err == nil && !slices.Equal(ips, real) {
			t.Fatal(c, ips, err)
		}
	}
}
func TestRouteConfigurationAndSOCKSDomainResolution(t *testing.T) {
	for _, c := range []Config{{Mode: "auto"}, {ProxyURL: "http://localhost:1"}, {Mode: "proxy"}, {Mode: "proxy", ProxyURL: "http://localhost:1", DNS: "cloudflare"}, {Mode: "proxy", ProxyURL: "ftp://localhost:1"}, {DNS: "0.0.0.0"}} {
		if _, err := New(c); err == nil {
			t.Fatal("accepted", c)
		}
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	done := make(chan string, 1)
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		r := bufio.NewReader(c)
		head := make([]byte, 2)
		io.ReadFull(r, head)
		io.CopyN(io.Discard, r, int64(head[1]))
		c.Write([]byte{5, 0})
		h := make([]byte, 5)
		io.ReadFull(r, h)
		if h[3] != 3 {
			done <- "not a domain"
			return
		}
		name := make([]byte, int(h[4])+2)
		io.ReadFull(r, name)
		done <- string(name[:len(name)-2])
		c.Write([]byte{5, 0, 0, 1, 127, 0, 0, 1, 0, 80})
	}()
	route, err := New(Config{Mode: "proxy", ProxyURL: "socks5h://" + ln.Addr().String()})
	if err != nil {
		t.Fatal(err)
	}
	c, err := route.DialContext(t.Context(), "tcp", "www.example.com:443")
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
	if got := <-done; got != "www.example.com" {
		t.Fatal(got)
	}
}
