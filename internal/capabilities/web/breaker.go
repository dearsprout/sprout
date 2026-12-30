package web

import (
	"context"
	"errors"
	"time"

	"github.com/dearsprout/sprout/internal/shared/network"
	"github.com/dearsprout/sprout/internal/shared/publicweb"
)

type responseInfo struct {
	status  int
	retryAt time.Time
	raw     string
}

func failureKind(status int, err error) string {
	switch {
	case status == 429:
		return "rate_limited"
	case status != 0 && status != 200:
		return "http_status"
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.Is(err, context.Canceled):
		return "cancelled"
	case errors.Is(err, publicweb.ErrBlocked), errors.Is(err, network.ErrAddressBlocked):
		return "blocked"
	case errors.Is(err, network.ErrTLS):
		return "tls"
	case errors.Is(err, network.ErrDNS):
		return "dns"
	case errors.Is(err, network.ErrProxy):
		return "proxy"
	case errors.Is(err, publicweb.ErrLimited):
		return "size_limit"
	case errors.Is(err, publicweb.ErrUnavailable):
		return "network"
	case errors.Is(err, ErrLogin):
		return "not_logged_in"
	case errors.Is(err, ErrQuota):
		return "quota"
	case errors.Is(err, ErrInvalidResponse), status == 200:
		return "invalid_response"
	default:
		return "engine"
	}
}

func (v *State) complete(now time.Time, info *responseInfo, err error) {
	var status int
	var until time.Time
	if info != nil {
		status, until = info.status, info.retryAt
	}
	// A concurrent request started before a backoff cannot end it early.
	if !v.OpenUntil.After(now) {
		v.OpenUntil = time.Time{}
		if err == nil {
			v.Failures = 0
		}
	}
	if err != nil {
		v.LastFailure, v.LastHTTPStatus, v.LastFailureAt = failureKind(status, err), status, now
		v.LastRetryAfter = ""
		if info != nil {
			v.LastRetryAfter = info.raw
		}
		v.Failures++
		if until.IsZero() && (status == 429 || v.Failures >= 3) {
			until = now.Add(time.Minute)
		}
	}
	if until.After(now) && until.After(v.OpenUntil) {
		v.OpenUntil = until
	}
}
