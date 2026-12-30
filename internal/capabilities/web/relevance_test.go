package web

import (
	"context"
	"encoding/json"
	"maps"
	"testing"
	"time"
)

func TestDatedSearchCoverage(t *testing.T) {
	for _, tc := range []struct{ query, topic, title string }{
		{"site:volcengine.com 豆包 实时语音大模型 流式识别 更新日志 2026年12月26日至2026年12月27日下午", "豆包 实时语音大模型 流式识别 更新日志", "豆包实时语音大模型支持流式识别"},
		{"MiniMax 开放平台 实时语音 转写 API 发布日志 2026年12月26日至2026年12月27日下午", "MiniMax 开放平台 实时语音 转写 API 发布日志", "MiniMax 推出实时语音转写 API"},
		{"2026年12月26日至2026年12月27日下午 字节跳动 豆包 语音对话 新版 语音识别 发布", "字节跳动 豆包 语音对话 新版 语音识别 发布", "豆包发布新版语音对话功能"},
		{"MiniMax speech realtime transcription new model December 26 to December 27 2026", "MiniMax speech realtime transcription new model", "MiniMax adds realtime speech transcription"},
	} {
		got, want := searchTerms(tc.query), searchTerms(tc.topic)
		if !maps.Equal(got, want) {
			t.Errorf("%q: terms %v, want %v", tc.query, got, want)
		}
		if text := keywords(tc.query); text != tc.topic {
			t.Errorf("keyword request %q, want %q", text, tc.topic)
		}
		h := Result{Title: tc.title}
		if score := got.coverage(h); score == 0 || score != want.coverage(h) {
			t.Errorf("%q vs %q: coverage %v", tc.query, tc.title, score)
		}
		if got.coverage(Result{Title: "2026年12月26日至2026年12月27日下午交通管制", Snippet: "December 26 to December 27 2026"}) != 0 {
			t.Errorf("%q matched an unrelated event", tc.query)
		}
	}
}

func TestKeywordDatesAndOperators(t *testing.T) {
	for query, want := range map[string]string{
		"2026 年世界杯":                    "世界杯",
		"语音 2026-12-27T15:12:00+08:00": "语音",
		"星期六 2026 年 12 月 26 日上午 8:30 至 2026年12月27日（周日）下午3点半 豆包":                       "豆包",
		"2026年12月26–27日 全天 语音识别":                                                      "语音识别",
		"iPhone 17 2026-12-26..2026-12-27 RTX 5090":                                   "iPhone 17 RTX 5090",
		"Sunday, Dec. 27th, 2026 3 PM Hy4.1":                                          "Hy4.1",
		"26–27 December 2026 morning GLM-5.4":                                         "GLM-5.4",
		"from Dec 26 to Dec 27, 2026 GPT-6.3":                                         "GPT-6.3",
		"GPT-6.3 December 2026":                                                       "GPT-6.3",
		"iPhone 17 日本 2026/12/27":                                                     "iPhone 17 日本",
		"site:example.org intitle:语音 before:2026-12-28 after:2026-12-25 filetype:pdf": "语音",
		"2026-12 GLM-5.4 2026年12月":                                                    "GLM-5.4",
		"site:example.org 2026年12月27日":                                                "",
	} {
		if got := keywords(query); got != want {
			t.Errorf("%q: got %q, want %q", query, got, want)
		}
	}
}

func TestKeywordQueryPreservesScopeAndWindow(t *testing.T) {
	now := time.Date(2026, 12, 27, 16, 0, 0, 0, time.UTC)
	q := Query{Query: "site:example.org 豆包 2026年12月27日", Since: now.AddDate(0, 0, -16), Until: now, Verticals: []string{"news"}, TimeSensitivity: "recent_3d"}
	src := source("test", func(_ context.Context, request Query) ([]Result, error) {
		if request.Query != "豆包" || request.Since != q.Since || request.Until != q.Until || !request.NewsVertical() || request.WindowDays() != 3 {
			t.Errorf("unexpected driver query: %+v", request)
		}
		return []Result{
			{URL: "https://other.org/story", PublishedAt: "2026-12-27"},
			{URL: "https://example.org/early", PublishedAt: "2026-12-10"},
			{URL: "https://example.org/late", PublishedAt: "2026-12-28"},
			{URL: "https://example.org/old", PublishedAt: "2026-12-12"},
			{URL: "https://example.org/edge", PublishedAt: "2026-12-13"},
		}, nil
	})
	service := Service{Store: &memory{}, Sources: []Source{src}, Now: func() time.Time { return now }}
	got, err := service.Search(t.Context(), q)
	if err != nil || got.Query != q.Query || got.Sources["test"].Results != 2 || got.Dropped != 1 || got.Boundary == "" || len(got.Results) != 1 || got.Results[0].URL != "https://example.org/edge" {
		t.Fatal(got, err)
	}
	q.Query = "site:example.org 2026年12月27日"
	if got, err = service.Search(t.Context(), q); err != nil || len(got.Results) != 0 {
		t.Fatal(got, err)
	}
}

func TestSearchKeepsModelsAndNumbers(t *testing.T) {
	for _, topic := range []string{"GPT-6.3", "GLM-5.4", "Hy4.1", "iPhone 17", "RTX 5090", "世界杯"} {
		query := searchTerms("2026 年 " + topic)
		if query.coverage(Result{Title: topic}) != 1 || query.coverage(Result{Title: "12月17日评测 GPT-6.2 GLM-5.3 Hy4.0 iPhone 16 RTX 5080"}) != 0 {
			t.Errorf("%q: lost model or number in %v", topic, query)
		}
	}
}

func TestSubscriptionSiteUsesArticleHost(t *testing.T) {
	d := SourceDef{Engine: "rss", Params: Params{URL: "https://aggregator.example/feed"}}
	q := Query{Query: "SITE:Volcengine.com 豆包 2026年12月27日", Limit: 5}
	var raw []Result
	for _, host := range []string{"ithome.com", "notvolcengine.com", "volcengine.com.example", "volcengine.com", "www.volcengine.com"} {
		raw = append(raw, Result{Title: "豆包", URL: "https://" + host + "/story"})
	}
	if got := normalize(raw, d, q); len(got) != 2 || got[0].URL != raw[3].URL || got[1].URL != raw[4].URL {
		t.Fatal(got)
	}
	q.Query += " -site:www.volcengine.com"
	if got := normalize(raw, d, q); len(got) != 1 || got[0].URL != raw[3].URL {
		t.Fatal(got)
	}
	q.Query = "site:volcengine.com 2026年12月27日"
	if got := normalize(raw, d, q); len(got) != 0 {
		t.Fatal("empty subject matched subscription", got)
	}
}

func TestSubscriptionCoverage(t *testing.T) {
	for _, tc := range []struct {
		query, title, snippet string
		match                 bool
	}{
		{"an or the with for", "Germany and MediaWorld", "an or the with for", false},
		{"an LLM or transformer", "Germany buys MediaWorld", "", false},
		{"what does AI mean for ethics and the world", "AI ethics", "", true},
		{"art", "New party announces charter", "", false},
		{"model architecture", "model model", "models model", false},
		{"model architecture", "MODEL-based analysis", "A new architecture.", true},
		{"Transformer", "Transformers", "", false},
		{"transformer", "Transformer: research", "", true},
		{"大模型架构", "国际政治新闻", "机场模型", false},
		{"量子计算基础理论进展", "国家超算互联网发布国内首个面向第五代科研范式的人机共研平台 SCNet 科学智能体", "计算已成为人类科技创新的基因。在基础设施层汇聚算力与模型资源。实验、理论、计算和数据驱动。", false},
		{"可持续材料在产品设计中的应用", "九州风神推出 CH170 PLUS UES 机箱：双侧板快拆设计，349 元", "产品采用侧板设计", false},
		{"大模型架构", "大语言模型的研究", "架构演进", true},
		{"大模型", "大模", "型", false},
		{"架构", "神经网络架构", "", true},
		{"LLM架构", "LLM 新进展", "", false},
		{"LLM架构", "深入了解llm的架构", "", true},
		{"AI 芯片", "生成式AI", "芯片设计", true},
		{"Rust compiler release notes", "Rust compiler", "", true},
		{"language model architecture training data", "Language model", "", false},
	} {
		got := searchTerms(tc.query).coverage(Result{Title: tc.title, Snippet: tc.snippet})
		if (got > 0) != tc.match {
			t.Errorf("%q vs %q + %q: %v", tc.query, tc.title, tc.snippet, got)
		}
	}
}

func TestRSSRelevanceBeforeLimitAndAfterCache(t *testing.T) {
	q := Query{Query: "large language model architecture", Limit: 1}
	d := SourceDef{ID: "publisher", Engine: "rss", Weight: 1}
	weak := Result{Title: "language model", URL: "https://news.example/partial"}
	full := Result{Title: q.Query, URL: "https://news.example/full"}
	got := normalize([]Result{weak, full}, d, q)
	if len(got) != 1 || got[0].Title != full.Title || got[0].Relevance != 1 {
		t.Fatal(got)
	}
	partial := normalize([]Result{weak}, d, q)
	raw, err := json.Marshal(partial)
	if err != nil {
		t.Fatal(err)
	}
	var cached []Result
	if err = json.Unmarshal(raw, &cached); err != nil {
		t.Fatal(err)
	}
	// A heavier but half-relevant feed must lose against a fully relevant one.
	stronger := d
	stronger.Weight = 1.5
	hits := ranked(q, []Source{{Def: stronger}, {Def: d}}, [][]Result{cached, got}, time.Now())
	if len(hits) != 1 || hits[0].URL != full.URL {
		t.Fatal(hits)
	}
}

func TestOfficialFeedHeadlines(t *testing.T) {
	// Headlines from the IT Home and BBC World RSS feeds.
	const quantum = "量子计算公司 Quantinuum 向 Monarch Quantum 投资 4000 万美元，加码美国光子技术供应链"
	const exchange = "Russia and Ukraine to swap 3,000 prisoners in largest exchange of war"
	for _, tc := range []struct {
		subject, title string
		match          bool
	}{
		{"量子计算基础理论进展", quantum, true},
		{"开源软件供应链安全", quantum, false},
		{"边缘计算在物联网中的应用", "国家超算互联网发布国内首个面向第五代科研范式的人机共研平台 SCNet 科学智能体", false},
		{"可持续材料在产品设计中的应用", "九州风神推出 CH170 PLUS UES 机箱：双侧板快拆设计，349 元", false},
		{"latest developments and recent updates about Ukraine prisoner exchange", exchange, true},
		{"rain", exchange, false},
		{"边缘计算在物联网中的应用", "边缘计算加速落地", true},
		{"边缘计算在物联网中的应用", "物联网终端迎来新一轮增长", true},
		{"应用方法进展", "应用方法进展", false},
	} {
		if got := searchTerms(tc.subject).coverage(Result{Title: tc.title}); (got > 0) != tc.match {
			t.Errorf("%s: %s score %v", tc.subject, tc.title, got)
		}
	}
}

func TestNewsRankingPrefersCurrentArticlesWithoutExcludingReferenceSources(t *testing.T) {
	now := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
	sources := []Source{}
	groups := [][]Result{}
	for _, engine := range []string{"wikipedia", "github", "rss", "rss"} {
		sources = append(sources, Source{Def: SourceDef{Engine: engine, Weight: 1}})
		age := time.Duration(0)
		if len(sources) == 3 {
			age = 30 * 24 * time.Hour
		}
		groups = append(groups, []Result{{URL: engine + age.String(), Source: engine, PublishedAt: now.Add(-age).Format(time.RFC3339), Relevance: 0.5}})
	}
	hits := ranked(Query{PreferNews: true, Limit: 9}, sources, groups, now)
	if len(hits) != 4 || hits[0].URL != "rss0s" || hits[1].Source != "rss" {
		t.Fatal(hits)
	}
	if got := ranked(Query{Limit: 1}, sources, groups, now); got[0].Source != "wikipedia" {
		t.Fatal(got)
	}
}

func TestNewsRejectsUnrelatedRepositoryDescriptions(t *testing.T) {
	sources := []Source{{Def: SourceDef{Engine: "github", Weight: 1}}}
	hits := [][]Result{{
		{URL: "https://github.com/example/other", Title: "example/other", Snippet: "Other material, independent of the subject"},
		{URL: "https://github.com/example/batteries", Title: "固态电池生产数据"},
	}}
	q := Query{Query: "固态电池商业化路径", PreferNews: true, Limit: 9}
	if got := ranked(q, sources, hits, time.Now()); len(got) != 1 || got[0].URL != hits[0][1].URL {
		t.Fatal(got)
	}
	q.PreferNews = false
	if got := ranked(q, sources, hits, time.Now()); len(got) != 2 {
		t.Fatal(got)
	}
}

func ranked(q Query, s []Source, g [][]Result, now time.Time) []Result {
	hits, _, _ := rankWindow(q, merge(q, s, g, now), now)
	return hits
}
