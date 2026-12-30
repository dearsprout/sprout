package settings

import (
	"context"
	"errors"
	"flag"
	"net/url"
	"testing"

	"github.com/dearsprout/sprout/internal/adapters/network"
	"github.com/dearsprout/sprout/internal/capabilities/web"
)

var liveFeedSearch = flag.Bool("live-feed-search", false, "query public builtins once per sample topic using temporary SQLite")
var liveFeedProxy = flag.String("live-feed-proxy", "", "explicit trusted HTTP CONNECT proxy for live search")

func TestLiveFeedPublicSearch(t *testing.T) {
	if !*liveFeedSearch {
		t.Skip("opt-in public network test")
	}
	cfg := network.Config{Mode: "direct"}
	if *liveFeedProxy != "" {
		cfg = network.Config{Mode: "proxy", ProxyURL: *liveFeedProxy}
	}
	route, err := network.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	transport := route.SearchTransport(nil)
	service := builtinFeedSearch(t, func(ctx context.Context, req web.Request) ([]byte, error) {
		u, err := url.Parse(req.URL)
		if err != nil || req.Bearer != "" || len(req.Body) > 0 {
			return nil, errors.New("unexpected authenticated or non-GET source")
		}
		raw, err := transport(ctx, req)
		if err != nil {
			t.Logf("%s: %v", u.Host, err)
		}
		return raw, err
	})
	news := map[string]bool{}
	for _, s := range service.Sources {
		switch s.Def.Engine {
		case "rss", "gdelt", "hn":
			news[s.Def.ID] = true
		}
	}
	for _, topic := range []string{"边缘计算在物联网中的应用", "量子计算基础理论进展", "大语言模型架构优化", "开源软件供应链安全", "可持续材料在产品设计中的应用", "数字艺术版权保护机制", "运动损伤预防科学方法"} {
		q := web.Query{Query: topic, LanguageCode: "zh", Limit: 10}
		res, err := service.Search(t.Context(), q)
		if err != nil {
			t.Errorf("%s: %v", topic, err)
			continue
		}
		count := 0
		bySource := map[string]int{}
		var top []string
		for _, hit := range res.Results {
			bySource[hit.Source]++
			if news[hit.Source] {
				count++
			}
			if len(top) < 3 {
				top = append(top, hit.Title)
			}
		}
		t.Logf("%s total=%d news=%d sources=%v top=%q", topic, len(res.Results), count, bySource, top)
	}
	for _, id := range []string{"@gdelt", "chinanews", "sspai", "ithome", "bbc-world"} {
		if err := service.Store.UpdateState(t.Context(), id, func(s *web.State) {
			t.Logf("%s requests=%d failures=%d last=%s http=%d retryAfter=%q", id, s.Used, s.Failures, s.LastFailure, s.LastHTTPStatus, s.LastRetryAfter)
		}); err != nil {
			t.Fatal(err)
		}
	}
}
