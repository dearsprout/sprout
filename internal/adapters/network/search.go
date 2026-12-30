package network

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptrace"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/dearsprout/sprout/internal/capabilities/web"
	contract "github.com/dearsprout/sprout/internal/shared/network"
	"github.com/dearsprout/sprout/internal/shared/publicweb"
)

// SearchTransport never uses endpoint transports, ambient proxies or cookie
// jars. Even configured RSS and SearXNG addresses must resolve publicly.
func (r *Route) SearchTransport(screen func(context.Context, string, map[string]string) error) web.Transport {
	transport := &http.Transport{DialContext: r.DialContext, DisableKeepAlives: true, TLSHandshakeTimeout: 15 * time.Second, MaxResponseHeaderBytes: 64 << 10}
	client := &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return func(ctx context.Context, in web.Request) ([]byte, error) {
		if !publicweb.AllowedURL(in.URL) {
			return nil, publicweb.ErrBlocked
		}
		method := http.MethodGet
		if len(in.Body) > 0 {
			method = http.MethodPost
		}
		req, err := http.NewRequestWithContext(ctx, method, in.URL, bytes.NewReader(in.Body))
		if err != nil {
			return nil, publicweb.ErrBlocked
		}
		headers := map[string]string{"Accept": "application/json, application/atom+xml, application/rss+xml, application/xml, text/xml", "User-Agent": "Sprout-Search/1.0 (public document reader)"}
		if method == http.MethodPost {
			headers["Content-Type"] = "application/json"
		}
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		if screen != nil {
			if err := screen(ctx, in.URL, headers); err != nil {
				return nil, errors.Join(publicweb.ErrBlocked, err)
			}
		}
		if in.Bearer != "" {
			if req.URL.Scheme != "https" {
				return nil, publicweb.ErrBlocked
			}
			req.Header.Set("Authorization", "Bearer "+in.Bearer)
		}
		// A proxy CONNECT can succeed while the target handshake stalls.
		// Keep the source deadline authoritative and never persist a URL or raw error.
		var handshakeFailed atomic.Bool
		trace := &httptrace.ClientTrace{TLSHandshakeDone: func(_ tls.ConnectionState, err error) { handshakeFailed.Store(err != nil) }}
		res, err := client.Do(req.WithContext(httptrace.WithClientTrace(ctx, trace)))
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if handshakeFailed.Load() {
				return nil, errors.Join(publicweb.ErrUnavailable, contract.ErrTLS)
			}
			for _, cause := range []error{ErrAddressBlocked, ErrDNS, ErrProxy, context.DeadlineExceeded} {
				if errors.Is(err, cause) {
					return nil, errors.Join(publicweb.ErrUnavailable, cause)
				}
			}
			return nil, publicweb.ErrUnavailable
		}
		defer res.Body.Close()
		if in.OnResponse != nil {
			raw := res.Header.Get("Retry-After")
			in.OnResponse(res.StatusCode, retryAfter(raw, time.Now().UTC()), raw)
		}
		if res.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("public search returned HTTP %d", res.StatusCode)
		}
		raw, err := io.ReadAll(io.LimitReader(res.Body, publicweb.MaxResponseBytes+1))
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, publicweb.ErrUnavailable
		}
		if len(raw) > publicweb.MaxResponseBytes {
			return nil, publicweb.ErrLimited
		}
		return raw, nil
	}
}

func retryAfter(value string, now time.Time) time.Time {
	value = strings.TrimSpace(value)
	if seconds, err := strconv.ParseUint(value, 10, 64); err == nil && seconds <= math.MaxInt64/uint64(time.Second) {
		return now.Add(time.Duration(seconds) * time.Second)
	}
	if at, err := http.ParseTime(value); err == nil && at.After(now) {
		return at.UTC()
	}
	return time.Time{}
}
