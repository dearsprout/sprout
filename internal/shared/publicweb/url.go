package publicweb

import (
	"errors"
	"net/netip"
	"net/url"
	"strings"
)

var ErrBlocked = errors.New("public page destination blocked")
var ErrUnavailable = errors.New("public page unavailable")
var ErrLimited = errors.New("public page exceeds reading limit")
var ErrUnsupported = errors.New("public page format unsupported")

func AllowedURL(raw string) bool {
	if len(raw) == 0 || len(raw) > 2048 || strings.ContainsAny(raw, "\\ \r\n\t") {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Opaque != "" || !ValidHostname(u.Hostname()) {
		return false
	}
	switch u.Scheme {
	case "http":
		return u.Port() == "" || u.Port() == "80"
	case "https":
		return u.Port() == "" || u.Port() == "443"
	}
	return false
}
func ValidHostname(host string) bool {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if len(host) > 253 || !strings.Contains(host, ".") {
		return false
	}
	if _, err := netip.ParseAddr(host); err == nil {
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
		for _, c := range label {
			if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
				return false
			}
		}
	}
	return true
}
