package network

import (
	"net/netip"
	"net/url"
	"strings"
)

func Origin(raw string) string {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.User != nil || parsed.Opaque != "" || parsed.Hostname() == "" ||
		parsed.Scheme != "http" && parsed.Scheme != "https" {
		return ""
	}
	host := strings.TrimSuffix(strings.ToLower(parsed.Hostname()), ".")
	if host == "" || len(host) > 253 {
		return ""
	}
	port := parsed.Port()
	if port != "" && !(parsed.Scheme == "http" && port == "80" || parsed.Scheme == "https" && port == "443") {
		return ""
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		if ip.Zone() != "" {
			return ""
		}
		ip = ip.Unmap()
		host = ip.String()
		if ip.Is6() {
			host = "[" + host + "]"
		}
	} else if !strings.Contains(host, ".") || strings.ContainsFunc(host, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '.' || r == '-')
	}) {
		return ""
	}
	return parsed.Scheme + "://" + host
}
