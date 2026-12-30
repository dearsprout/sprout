package publicweb

import (
	"strings"
	"testing"
)

func TestPublisherDateMetadata(t *testing.T) {
	const citation = `<meta name="citation_date" content="2026/11/23" /><meta name="citation_online_date" content="2026/11/23" />`
	const openGraph = `<meta property="article:modified_time" content="2026-06-22T08:57:46.000Z"/><meta property="article:published_time" content="2026-06-20T09:00:04.000Z"/>`
	const article = `<script type="application/ld+json">{"@type":"NewsArticle","datePublished":"2026-06-20T09:00:04.000Z","dateModified":"2026-06-22T08:57:46.000Z"}</script>`
	for _, tc := range []struct{ head, want, source string }{
		{citation, "2026-11-23", "citation_date"},
		{openGraph + article, "2026-06-20T09:00:04.000Z", "article:published_time"},
		{article + openGraph, "2026-06-20T09:00:04.000Z", "json-ld"},
		{article, "2026-06-20T09:00:04.000Z", "json-ld"},
		{`<meta name="citation_publication_date" content="2026/3/2">`, "2026-03-02", "citation_publication_date"},
		{`<meta name="DC.Date" content="2026-11-23">`, "2026-11-23", "dc.date"},
		{`<script type="application/ld+json">[{"@graph":[{"datePublished":"2026-01-15","comment":{"datePublished":"2026-02-16"}}]}]</script>`, "2026-01-15", "json-ld"},
		{citation + article, "", ""},
		{`<script type="application/ld+json">{"author":{"datePublished":"2026-11-23"}}</script>`, "", ""},
		{`<meta name="citation_date" content="2026/02/31">`, "", ""},
	} {
		got, err := extract([]byte("<head>"+tc.head+"</head><p>Paper</p>"), "text/html", "https://journal.example/article")
		if err != nil || len(got.paragraphs) != 1 || got.paragraphs[0].Text != "Paper" {
			t.Fatal(got, err)
		}
		if tc.want == "" && got.publication != nil || tc.want != "" && (got.publication == nil || got.publication.Value != tc.want || !strings.Contains(got.publication.Evidence, tc.source)) {
			t.Errorf("%s: %+v", tc.head, got.publication)
		}
	}
}

// Page layouts seen on news, research and government sites, with invented text.
// In two cases the path date differs from the publisher's PubDate.
func TestPublicationDateLayouts(t *testing.T) {
	const news = `<html><head><meta charset="utf-8"><meta name="publishdate" content="2026-12-15"><title>示例城市开放新图书馆</title></head><body>
<div class="nav"><a href="/">首页</a> &gt; <a class="column"></a> &gt; 正文</div>
<div class="top"><div class="time"><span class="year"><em>2026</em></span> <span class="day"><em>12</em>/<em>15</em></span> <span class="clock">15:03:36</span></div>
<div class="source">来源：示例通讯 </div><h1><span class="title">示例城市开放新图书馆</span> <span class="audio"></span></h1></div>
<div class="mobile"><h1><span class="title">示例城市开放新图书馆</span></h1> <div class="info"> 2026-12-15 15:03:36 <span> 来源：示例通讯 </span></div></div>
<div id="detail"><p>新馆于12月14日试运行，周末延长开放。</p></div></body></html>`
	const floated = `<html><head><title>Sorting Leaves by Shape</title><style>.note { position: absolute }</style></head><body><h1>Sorting Leaves by Shape</h1>
<d-article><div class="authors" data-published=""><div>Ada Example¹*, Lin Sample²*<div style="float: right;">October 19, 2026</div></div>
<p>* Equal contribution</p><p>¹ Example Lab; ² Sample Institute</p></div><div><span class="note">tl;dr</span><p>We sort leaves by outline.</p></div></d-article></body></html>`
	const byline = `<html><head><title>Counting Birds at Dawn</title></head><body><h1>Counting Birds at Dawn</h1><d-article><div class="authors">
<p><span class="name">Ada Example*</span>, <span class="name">Lin Sample*</span></p><p><span class="name">Kim Placeholder</span></p><p>December 9, 2026</p></div>
<div><span class="note">TL;DR</span><p>Counts rise before sunrise.</p></div><h2 id="intro">1) Intro</h2><p>We counted on November 2, 2026 and again a week later.</p></d-article></body></html>`
	notice := func(meta, visible, body string) string {
		return `<html><head><title>示例通知</title><meta name="PubDate" content="` + meta + `" /></head><body><h2>示例通知</h2><h2></h2>
<div class="info"><div class="left"><span>` + visible + `</span> <!--<span>来源: </span>--></div><div class="right">字体 [ <a href="#">大</a> <a href="#">中</a> ]</div></div>
<div class="content">` + body + `</div><!-- <p>来源： &nbsp;发布时间：2025年01月01日 &nbsp;</p> --></body></html>`
	}
	for _, tc := range []struct{ name, path, body, date, source string }{
		{"desktop and mobile headers", "/energy/20261215/0a1b2c/c.html", news, "2026-12-15", "header 2026-12-15 15:03:36 来源："},
		{"floated date", "/2026/leaves/", floated, "2026-10-19", "header October 19, 2026"},
		{"date after byline", "/2026/birds/", byline, "2026-12-09", "header December 9, 2026"},
		{"matching path", "/202609/t20260907_101.html", notice("2026-09-07", "2026-09-07", "<p>规划自印发之日起实施。</p>"), "2026-09-07", "pubdate"},
		{"reprint date in body", "/202612/t20261211_102.html", notice("2026-12-11", "2026-12-11", "<p>会议于9日举行。</p><p>作者：示例 来源：示例报 发布时间：2026年12月10日</p>"), "2026-12-11", "pubdate"},
		{"path earlier", "/202604/t20260428_103.html", notice("2026-04-29", "2026-04-29", "<p>指南共十四条。</p>"), "2026-04-29", "pubdate"},
		{"path later", "/202606/t20260603_104.html", notice("2026-06-01", "2026-06-01", "<p>行动为期四个月。</p>"), "2026-06-01", "pubdate"},
	} {
		doc, err := extract([]byte(tc.body), "text/html", "https://publisher.example"+tc.path)
		if err != nil || doc.publication == nil || doc.publication.Value != tc.date || !strings.Contains(doc.publication.Evidence, tc.source) {
			t.Errorf("%s: %+v %v", tc.name, doc.publication, err)
		}
	}
}

func TestPublicationHeaderPrecedenceAndScope(t *testing.T) {
	for _, tc := range []struct{ body, path, want string }{
		{"<h1>Study</h1><div>Oct 19, 2026</div>", "/x", "2026-10-19"},
		{"<p>October 19, 2026</p>", "/x", ""},
		{"<h1>Study</h1><p>Discussed October 19, 2026</p>", "/x", ""},
		{"<h1>Study</h1>" + strings.Repeat("<p>Body</p>", 6) + "<p>October 19, 2026</p>", "/x", ""},
		{"<h1>Study</h1><p>October 19, 2026</p><p>Oct 20, 2026</p>", "/20261019/x", ""},
		{"<p>News</p>", "/energy/20261215/abc", "2026-12-15"},
		{"<p>News</p>", "/energy/20260230/abc", ""},
		{"<p>News</p>", "/energy/20261215/20261216/abc", ""},
		{"<p>News</p>", "/x?next=/20261215/", ""},
		{"<h1>会议</h1><div>发布时间：2026-12-11</div><p>会议于2026年12月9日举行。</p>", "/t20261209_135.html", "2026-12-11"},
		{"<h1>会议</h1><div>2026年12月11日 09:40 来源：中国新闻</div>", "/x", "2026-12-11"},
		{"<span>发布日期：</span><span>2026年2月1日</span>", "/x", "2026-02-01"},
		{"<div>时间：2026-12-11</div>", "/x", "2026-12-11"},
		{"<h2>推荐</h2>" + strings.Repeat("<p>导航</p>", 6) + "<h1>报道</h1><div>发布时间 2026年12月11日</div>", "/x", "2026-12-11"},
		{"<div>发布日期</div><div>2026-12-11</div>", "/x", "2026-12-11"},
		{"<p>2026-12-09 开幕</p>", "/t20261211/news", "2026-12-11"},
		{"<meta name=PubDate content=2026-01-03><div>时间：2026-01-02</div>", "/2026/01/01/abc", "2026-01-03"},
		{"<p>举办时间：2026-02-03</p>", "/news/2026/01/01/abc", "2026-01-01"},
		{"<p>2026年12月9日举行</p>", "/t20261211_123.html", "2026-12-11"},
		{"<p>活动时间：2026-12-09</p><p hidden>发布时间：2026-12-11</p>", "/news?link=/t20261211_123", ""},
		{"<p>时间：2026-02-30</p>", "/2026/02/31/x", ""},
		{strings.Repeat("<p>正文</p>", 6) + "<p>时间：2026-01-03</p>", "/x", ""},
	} {
		doc, err := extract([]byte(tc.body), "text/html", "https://example.org"+tc.path)
		got := ""
		if doc.publication != nil {
			got = doc.publication.Value
		}
		if err != nil || got != tc.want {
			t.Errorf("%s: %s, want %s (%v)", tc.body, got, tc.want, err)
		}
	}
}
