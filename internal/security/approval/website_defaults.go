package approval

import (
	"fmt"
	"net/netip"
	"net/url"
	"strings"

	permissions "github.com/dearsprout/sprout/internal/security/review/permission"
	"golang.org/x/net/idna"
	"golang.org/x/net/publicsuffix"
)

func normalizedWebsite(raw string) (string, string, error) {
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Opaque != "" || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") || (u.Scheme != "https" && u.Scheme != "http") {
		return "", "", fmt.Errorf("invalid website origin")
	}
	host, err := idna.Lookup.ToASCII(strings.TrimSuffix(strings.ToLower(u.Hostname()), "."))
	if err != nil || host == "" || strings.ContainsAny(host, "*:/") {
		return "", "", fmt.Errorf("invalid website host")
	}
	if _, err := netip.ParseAddr(host); err == nil {
		return "", "", fmt.Errorf("website defaults cannot contain IP addresses")
	}
	if _, err := publicsuffix.EffectiveTLDPlusOne(host); err != nil {
		return "", "", fmt.Errorf("website defaults cannot cover a public suffix")
	}
	port := u.Port()
	if port != "" && !(u.Scheme == "https" && port == "443" || u.Scheme == "http" && port == "80") {
		return "", "", fmt.Errorf("website default requires standard port")
	}
	return u.Scheme + "://" + host, host, nil
}

func ValidateWebsiteCatalog(c permissions.WebsiteCatalog) error {
	if c.Version == "" || len(c.Rules) == 0 {
		return fmt.Errorf("empty website catalog")
	}
	ids, origins := map[string]bool{}, map[string]bool{}
	for _, r := range c.Rules {
		origin, _, err := normalizedWebsite(r.Origin)
		if err != nil || origin != r.Origin || r.ID == "" || ids[r.ID] || origins[r.Origin] {
			return fmt.Errorf("invalid or duplicate website default %q", r.ID)
		}
		ids[r.ID], origins[r.Origin] = true, true
	}
	return nil
}

// MatchWebsiteDefault uses whole DNS labels. HTTPS and HTTP remain separate.
// Catalog validation includes PRIVATE public suffixes (e.g. github.io).
func MatchWebsiteDefault(origin string, rules []permissions.WebsiteRule) string {
	canonical, host, err := normalizedWebsite(origin)
	if err != nil {
		return ""
	}
	best, size := "", -1
	for _, r := range rules {
		base, root, err := normalizedWebsite(r.Origin)
		if err != nil {
			continue
		}
		if canonical == base {
			return r.ID
		}
		if r.IncludeSubdomains && strings.SplitN(canonical, ":", 2)[0] == strings.SplitN(base, ":", 2)[0] && strings.HasSuffix(host, "."+root) && len(root) > size {
			best, size = r.ID, len(root)
		}
	}
	return best
}
