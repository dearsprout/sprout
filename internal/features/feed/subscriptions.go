package feed

import (
	"context"
	"net/url"
	"regexp"
	"strings"
	"time"

	webcap "github.com/dearsprout/sprout/internal/capabilities/web"
	webdata "github.com/dearsprout/sprout/internal/features/web/contract"
	"github.com/dearsprout/sprout/internal/shared/publicweb"
)

type Subscriptions []webcap.SourceDef

var _ webcap.SourceProvider = Subscriptions(nil)

func (s Subscriptions) SearchSources(ctx context.Context) ([]webcap.SourceDef, error) {
	return s, ctx.Err()
}

var feedPath = regexp.MustCompile(`(?i)(?:^|/)(?:rss|atom|feeds?)(?:/|$)|\.(?:xml|rss|atom)$`)
var subscriptionLabel = regexp.MustCompile(`(?i)(?:^|\s)(?:rss|atom|订阅源|订阅)[：:\s]*$`)

// Preferences are free text. Project only explicit public feed addresses,
// never the rest of the brief, URL credentials or private query parameters.
func ParseSubscriptions(prompt string) Subscriptions {
	var out Subscriptions
	seen := map[string]bool{}
	for _, line := range strings.Split(prompt, "\n") {
		for _, raw := range webdata.SourceURLs(line) {
			u, err := url.Parse(raw)
			if err != nil || seen[raw] {
				continue
			}
			before, _, _ := strings.Cut(line, raw)
			if !feedPath.MatchString(u.Path) && !subscriptionLabel.MatchString(before) {
				continue
			}
			d := webcap.SourceDef{ID: "feed_" + publicweb.Digest([]byte(raw))[:24], Engine: "rss", Verticals: []string{"news"}, Weight: 1, Timeout: 8 * time.Second, Params: webcap.Params{URL: raw}}
			if d.Validate() != nil {
				continue
			}
			seen[raw] = true
			out = append(out, d)
			if len(out) == 16 {
				return out
			}
		}
	}
	return out
}
