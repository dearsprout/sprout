package config

import (
	"errors"
	"net/netip"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
)

// ExternalAccess is opt-in. An explicitly empty section must fail validation.
type ExternalAccess struct {
	PublicOrigin    string         `yaml:"public_origin"`
	LANOrigin       string         `yaml:"lan_origin,omitempty"`
	TrustedProxies  []netip.Addr   `yaml:"trusted_proxies"`
	LANCIDRs        []netip.Prefix `yaml:"lan_cidrs,omitempty"`
	TokenDigestFile string         `yaml:"token_digest_file,omitempty"`
}

func (a *ExternalAccess) validate(home string) error {
	public, ok := accessOrigin(a.PublicOrigin)
	if !ok {
		return errors.New("external_access.public_origin must be an HTTPS origin")
	}
	if a.LANOrigin != "" {
		lan, ok := accessOrigin(a.LANOrigin)
		if !ok || lan.Hostname() != public.Hostname() || lan.Host == public.Host {
			return errors.New("external_access.lan_origin must use HTTPS on the same host and a different port")
		}
	}
	if (a.LANOrigin == "") != (len(a.LANCIDRs) == 0) {
		return errors.New("external_access.lan_origin and lan_cidrs must be set together")
	}
	if len(a.TrustedProxies) == 0 {
		return errors.New("external_access.trusted_proxies requires at least one literal IP")
	}
	for i, ip := range a.TrustedProxies {
		if !ip.IsValid() || ip.Zone() != "" || ip.IsUnspecified() || ip.IsMulticast() {
			return errors.New("external_access.trusted_proxies requires literal unicast IPs")
		}
		a.TrustedProxies[i] = ip.Unmap()
	}
	for _, prefix := range a.LANCIDRs {
		if !privateCIDR(prefix) {
			return errors.New("external_access.lan_cidrs requires canonical private networks")
		}
	}
	if a.TokenDigestFile == "" {
		a.TokenDigestFile = filepath.Join(home, "access.sha256")
	}
	if !filepath.IsAbs(a.TokenDigestFile) || filepath.Clean(a.TokenDigestFile) != a.TokenDigestFile {
		return errors.New("external_access.token_digest_file must be an absolute file path")
	}
	return nil
}

func accessOrigin(raw string) (*url.URL, bool) {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || raw != "https://"+u.Host ||
		strings.ContainsAny(u.Host, "%,*") || strings.ToLower(u.Host) != u.Host || strings.HasSuffix(u.Host, ":") {
		return nil, false
	}
	// Browsers serialize the default HTTPS port without ":443".
	if p := u.Port(); p != "" {
		port, err := strconv.ParseUint(p, 10, 16)
		if err != nil || port == 0 || port == 443 || strconv.FormatUint(port, 10) != p {
			return nil, false
		}
	}
	return u, true
}

func privateCIDR(p netip.Prefix) bool {
	if !p.IsValid() || p != p.Masked() {
		return false
	}
	for _, block := range []string{"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "fc00::/7"} {
		private := netip.MustParsePrefix(block)
		if p.Bits() >= private.Bits() && private.Contains(p.Addr()) {
			return true
		}
	}
	return false
}
