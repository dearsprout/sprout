package settings

import (
	"strings"
	"testing"

	feeddata "github.com/dearsprout/sprout/internal/features/feed/contract"
)

func TestBrowserUserAgentConfig(t *testing.T) {
	t.Setenv("SPROUT_HOME", t.TempDir())
	t.Setenv("SPROUT_CONFIG", "")
	for _, value := range []string{"", "SproutTest/1.0", "Mozilla/5.0 (Macintosh) Chrome/158.0.0.0"} {
		t.Setenv("SPROUT_BROWSER_USER_AGENT", value)
		cfg, err := Load("", "", nil)
		if err != nil || cfg.BrowserUserAgent != value {
			t.Fatalf("UA config: %q, %v", cfg.BrowserUserAgent, err)
		}
	}
	for _, value := range []string{"agent\r\nX-Test: injected", strings.Repeat("a", 2049)} {
		t.Setenv("SPROUT_BROWSER_USER_AGENT", value)
		if _, err := Load("", "", nil); err == nil || !strings.Contains(err.Error(), "SPROUT_BROWSER_USER_AGENT") {
			t.Fatal("invalid UA config accepted", err)
		}
	}
}

func TestFeedSystemDefaultsWithoutEnvironmentOptIn(t *testing.T) {
	t.Setenv("SPROUT_HOME", t.TempDir())
	t.Setenv("SPROUT_CONFIG", "")
	for _, raw := range []string{"", "{}", `{"controls":{"disabled":true}}`} {
		t.Run(raw, func(t *testing.T) {
			t.Setenv("SPROUT_FEED_SYSTEM", raw)
			cfg, err := Load("", "", nil)
			if err != nil || cfg.FeedSystem.Policy != feeddata.ScheduleSystem {
				t.Fatalf("system scheduling requires opt-in: %+v, %v", cfg.FeedSystem, err)
			}
		})
	}
}

func TestFeedSystemStrictControls(t *testing.T) {
	t.Setenv("SPROUT_HOME", t.TempDir())
	t.Setenv("SPROUT_CONFIG", "")
	t.Setenv("SPROUT_FEED_SYSTEM", `{"controls":{"shortsPaused":true}}`)
	cfg, err := Load("", "", nil)
	if err != nil || cfg.FeedSystem.Controls == nil || *cfg.FeedSystem.Controls != (feeddata.SystemControls{ShortsPaused: true}) {
		t.Fatalf("stored controls: %+v, %v", cfg.FeedSystem, err)
	}
	for _, key := range []string{"shortPaused", "oneSignalStarts"} {
		t.Setenv("SPROUT_FEED_SYSTEM", `{"controls":{"`+key+`":true}}`)
		if _, err := Load("", "", nil); err == nil {
			t.Fatal("unknown control accepted", key)
		}
	}
}

func TestNetworkConfig(t *testing.T) {
	t.Setenv("SPROUT_HOME", t.TempDir())
	t.Setenv("SPROUT_CONFIG", "")
	t.Setenv("SPROUT_NETWORK_MODE", "proxy")
	t.Setenv("SPROUT_NETWORK_PROXY", "http://127.0.0.1:9999")
	t.Setenv("SPROUT_NETWORK_DNS", "")
	cfg, err := Load("", "", nil)
	if err != nil || cfg.Network.Mode != "proxy" {
		t.Fatal(cfg.Network, err)
	}
	t.Setenv("SPROUT_NETWORK_DNS", "cloudflare")
	if _, err := Load("", "", nil); err == nil {
		t.Fatal("proxy DNS override accepted")
	}
}

func TestSearchConfigurationIsIndependent(t *testing.T) {
	t.Setenv("SPROUT_HOME", t.TempDir())
	t.Setenv("SPROUT_CONFIG", "")
	t.Setenv("SPROUT_BROWSER", "auto")
	t.Setenv("SPROUT_LISTEN", "127.0.0.1:0")
	t.Setenv("SPROUT_MODEL_API_KEY", "model-key-not-for-search")
	cfg, err := Load("", "", nil)
	if err != nil || len(cfg.Secrets) != 0 {
		t.Fatal(err)
	}
	t.Setenv("SPROUT_SECRETS", "{tavily: search-only-fixture}")
	cfg, err = Load("", "", nil)
	if err != nil || cfg.Secrets["tavily"] != "search-only-fixture" {
		t.Fatal("secret configuration failed", err)
	}
}

func TestFeedTimeZoneMustComeFromUserContext(t *testing.T) {
	t.Setenv("SPROUT_HOME", t.TempDir())
	t.Setenv("SPROUT_CONFIG", "")
	t.Setenv("SPROUT_FEED_SYSTEM", `{"timeZone":"Asia/Shanghai"}`)
	if _, err := Load("", "", nil); err == nil {
		t.Fatal("removed Feed-only timezone override accepted")
	}
}
