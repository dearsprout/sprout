package feed

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestSubscriptionProjection(t *testing.T) {
	raw := `private note https://example.org/home
RSS: https://publisher.example/updates
https://publisher.example/atom.xml
https://publisher.example/atom.xml
https://127.0.0.1/rss
https://publisher.example/feed?token=private
https://news.google.com/rss`
	defs, err := ParseSubscriptions(raw).SearchSources(t.Context())
	body, _ := json.Marshal(defs)
	if err != nil || len(defs) != 2 || strings.Contains(string(body), "private") || defs[0].Params.URL != "https://publisher.example/updates" || defs[1].Engine != "rss" {
		t.Fatal(defs, err)
	}
}
