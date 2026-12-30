package safeguards_test

import (
	product "github.com/dearsprout/sprout/internal/features/safeguards"
	"github.com/dearsprout/sprout/internal/security/approval"
	"testing"
)

func TestEmbeddedWebsiteDefaults(t *testing.T) {
	c, err := product.DefaultWebsites()
	if err != nil {
		t.Fatal(err)
	}
	if err := approval.ValidateWebsiteCatalog(c); err != nil {
		t.Fatal(err)
	}
	if len(c.Rules) != 94 {
		t.Fatalf("expected 94 audited origins, got %d", len(c.Rules))
	}
	for _, r := range c.Rules {
		if r.IncludeSubdomains {
			t.Fatalf("audited exact origin broadened: %s", r.Origin)
		}
	}
	for _, origin := range []string{"https://www.baidu.com", "http://www.baidu.com", "https://arxiv.org", "https://www.ifanr.com", "https://cn.bing.com"} {
		if approval.MatchWebsiteDefault(origin, c.Rules) == "" {
			t.Error("missing", origin)
		}
	}
}
