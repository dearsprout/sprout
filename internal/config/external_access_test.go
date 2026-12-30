package config

import (
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestExternalAccessConfig(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, "config.yaml")
	const base = `external_access:
  public_origin: https://sprout.test:8443
  trusted_proxies: ["192.168.1.4", "::ffff:192.168.1.5", "fd00::1"]
`
	const lan = `  lan_origin: https://sprout.test
  lan_cidrs: ["192.168.1.0/24", "fd00::/8"]
`
	load := func(raw string) (Config, error) {
		t.Helper()
		if err := os.WriteFile(path, []byte("version: 1\n"+raw), 0600); err != nil {
			t.Fatal(err)
		}
		return (Loader{}).Load(home, path, nil)
	}
	for _, tc := range []struct{ name, raw string }{
		{"absent", "settings: {}\n"}, {"public", base}, {"dual", base + lan},
		{"custom", base + "  token_digest_file: /private/access.sha256\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := load(tc.raw)
			if err != nil {
				t.Fatal(err)
			}
			a := cfg.ExternalAccess
			if tc.name == "absent" {
				if a != nil {
					t.Fatal("unexpected external access")
				}
				return
			}
			want := filepath.Join(home, "access.sha256")
			if tc.name == "custom" {
				want = "/private/access.sha256"
			}
			if a == nil || a.TokenDigestFile != want || len(a.TrustedProxies) != 3 ||
				a.TrustedProxies[1] != netip.MustParseAddr("192.168.1.5") || (tc.name == "dual") != (len(a.LANCIDRs) == 2) {
				t.Fatal("external access settings were lost")
			}
		})
	}
	for _, tc := range []struct{ from, to string }{
		{"https://sprout.test:8443", "http://sprout.test:8443"}, {":8443", ":0"}, {":8443", ":65536"},
		{":8443", ":443"}, {":8443", ":8443/"}, {":8443", ":8443?"}, {":8443", ":8443#"},
		{"//sprout.test:8443", "//user@sprout.test:8443"}, {":8443", ""}, {"https://sprout.test\n", "https://other.test\n"},
		{"192.168.1.4", "proxy.test"}, {"192.168.1.4", "192.168.1.0/24"}, {"192.168.1.4", "fe80::1%en0"},
		{"192.168.1.4", "0.0.0.0"}, {"192.168.1.0/24", "192.168.1.8/24"},
		{"192.168.1.0/24", "192.168.0.0/15"}, {"192.168.1.0/24", "0.0.0.0/0"}, {"fd00::/8", "fc00::/6"},
		{"lan_cidrs:", "unknown:"}, {"  lan_origin: https://sprout.test\n", ""},
		{"external_access:", "external_access:\n  token_digest_file: ./access"},
	} {
		if _, err := load(strings.Replace(base+lan, tc.from, tc.to, 1)); err == nil {
			t.Errorf("accepted invalid replacement %q -> %q", tc.from, tc.to)
		}
	}
	for _, raw := range []string{"external_access: {}", "external_access: null", base + "  lan_origin: https://sprout.test", "external_access: {public_origin: https://sprout.test}"} {
		if _, err := load(raw); err == nil {
			t.Error("accepted incomplete external_access")
		}
	}
}
