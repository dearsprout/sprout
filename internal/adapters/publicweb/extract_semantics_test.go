package publicweb

import (
	publicwebcontract "github.com/dearsprout/sprout/internal/shared/publicweb"
)

import (
	"errors"
	"golang.org/x/net/html"
	"reflect"
	"strings"
	"testing"
)

func TestExtractHTMLTreeVisibleClaims(t *testing.T) {
	cases := []struct {
		name, body string
		want       []string
		absent     []string
	}{
		{"independent-hidden-nonvoid-self-close", `<p>The feature is <span hidden/>not </span>available.</p>`, []string{"The feature is available."}, []string{"not", "The feature is not available."}},
		{"hidden-nonvoid-div-self-close", `<div hidden/><p>Secret.</p></div><p>Visible.</p>`, []string{"Visible."}, []string{"Secret."}},
		{"visible-nonvoid-self-close", `<p>A<span/>B</span>C.</p>`, []string{"ABC."}, nil},
		{"nested-hidden", `<p>A <span hidden>Secret <em>nested</em></span>B.</p>`, []string{"A B."}, []string{"Secret", "nested"}},
		{"mismatched-close", `<p>A <span hidden>Secret</div>still secret</span>B.</p>`, []string{"A B."}, []string{"Secret", "still secret"}},
		{"implicit-paragraph-close", `<p hidden>Secret.<p>Visible.</p>`, []string{"Visible."}, []string{"Secret."}},
		{"table-foster-parenting", `<table hidden><p>Visible outside table.</p><tr><td>Secret cell.</td></tr></table>`, []string{"Visible outside table."}, []string{"Secret cell."}},
		{"formatting-adoption", `<p><b hidden>Secret<i>also secret</b>Visible.</i></p>`, []string{"Visible."}, []string{"Secret", "also secret"}},
		{"first-aria-attribute", `<p>The feature is <span aria-hidden="true" aria-hidden="false">not </span>available.</p>`, []string{"The feature is available."}, []string{"not"}},
		{"first-style-attribute", `<p><span style="display:inline" style="display:none">Visible.</span></p>`, []string{"Visible."}, nil},
		{"style-whitespace", `<p>A<span style="display: 	 none">secret</span>B.</p>`, []string{"AB."}, []string{"secret"}},
		{"void-elements", `<p>A<input hidden/>B<br>C<img hidden/>D.</p>`, []string{"AB", "CD."}, nil},
		{"inline-adjacency", `<p>The feature is avail<b>able</b><span hidden>not</span>.</p>`, []string{"The feature is available."}, []string{"not"}},
		{"foreign-content", `<p>A<svg><text>SVG text</text><foreignObject><div>Foreign HTML</div></foreignObject></svg>B<math><mi>Math text</mi></math>C.</p>`, []string{"ABC."}, []string{"SVG text", "Foreign HTML", "Math text"}},
		{"foreign-breakout", `<svg><g><p>Visible escaped SVG.</p></g></svg>`, []string{"Visible escaped SVG."}, nil},
		{"foreign-self-close", `<svg/><p>Visible.</p>`, []string{"Visible."}, nil},
		{"script-self-close", `<script/>Secret script</script><p>Visible.</p>`, []string{"Visible."}, []string{"Secret script"}},
		{"script-template-noscript", `<script>const x="<p>Secret script</p>";</script><template><p>Secret template</p></template><noscript>Secret fallback</noscript><p>Visible.</p>`, []string{"Visible."}, []string{"Secret script", "Secret template", "Secret fallback"}},
		{"embedded-fallback", `<iframe>Secret iframe fallback</iframe><object>Unconfirmed object fallback</object><canvas>Secret canvas fallback</canvas><p>Visible.</p>`, []string{"Visible."}, []string{"Secret iframe", "Unconfirmed object", "Secret canvas"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			n, _, _ := testNetwork(t, textHandler(tc.body))
			p, err := read(t.Context(), "http://public.example/semantics", n)
			if err != nil || !p.Valid() {
				t.Fatalf("HTTP extraction failed: %s/%s %v", p.Status, p.Reason, err)
			}
			got := make([]string, len(p.Paragraphs))
			for i, paragraph := range p.Paragraphs {
				got[i] = paragraph.Text
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("tree claim mismatch: got=%q want=%q", got, tc.want)
			}
			for _, quote := range tc.absent {
				if strings.Contains(pageText(p), quote) {
					t.Fatalf("hidden/inert text became evidence %q", quote)
				}
			}
		})
	}
}

// Independent oracle for the original bug: the parser makes the negation an
// actual child of the hidden span. No product extraction helper is used here.
func TestExtractIndependentHiddenTreeOracle(t *testing.T) {
	raw := `<p>The feature is <span hidden/>not </span>available.</p>`
	root, err := html.Parse(strings.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	var hidden, visible strings.Builder
	var walk func(*html.Node, bool)
	walk = func(n *html.Node, isHidden bool) {
		for _, a := range n.Attr {
			if a.Key == "hidden" {
				isHidden = true
			}
		}
		if n.Type == html.TextNode {
			if isHidden {
				hidden.WriteString(n.Data)
			} else {
				visible.WriteString(n.Data)
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c, isHidden)
		}
	}
	walk(root, false)
	if hidden.String() != "not " || visible.String() != "The feature is available." {
		t.Fatalf("oracle assumption changed hidden=%q visible=%q", hidden.String(), visible.String())
	}
	n, _, _ := testNetwork(t, textHandler(raw))
	p, err := read(t.Context(), "http://public.example/status", n)
	if err != nil || !strings.Contains(pageText(p), visible.String()) || strings.Contains(pageText(p), "The feature is not available.") {
		t.Fatalf("HTTP/tree mismatch: %v %+v", err, p.Paragraphs)
	}
}

func TestExtractTreeBaseLinksAndDuplicateAttributes(t *testing.T) {
	cases := []struct {
		name, body  string
		urls, texts []string
		omitted     int
	}{
		{"first-href", `<p><a href="/first" href="/last">First <span hidden>secret</span>source</a></p>`, []string{"http://public.example/first"}, []string{"First source"}, 0},
		{"late-hidden-base", `<p><a href="first">First</a></p><base hidden href="https://origin.example/base/"><p><a href="second">Second</a></p>`, []string{"https://origin.example/base/first", "https://origin.example/base/second"}, []string{"First", "Second"}, 0},
		{"inert-template-base", `<template><base href="https://wrong.example/"><a href="secret">Secret</a></template><a href="/actual">Actual</a>`, []string{"http://public.example/actual"}, []string{"Actual"}, 0},
		{"foreign-base", `<svg><base href="https://wrong.example/"/></svg><a href="actual">Actual</a>`, []string{"http://public.example/actual"}, []string{"Actual"}, 0},
		{"html-integration-base", `<svg><foreignObject><base href="https://origin.example/"></foreignObject></svg><a href="actual">Actual</a>`, []string{"https://origin.example/actual"}, []string{"Actual"}, 0},
		{"private-first-base", `<base href="http://127.0.0.1/"><base href="https://public.example/"><a href="secret">Secret link</a><a href="https://origin.example/actual">Actual</a>`, []string{"https://origin.example/actual"}, []string{"Actual"}, 1},
		{"invalid-first-base", `<base href="https://%zz/"><a href="relative">Relative</a><a href="https://origin.example/actual">Actual</a>`, []string{"https://origin.example/actual"}, []string{"Actual"}, 1},
		{"duplicate-base-href", `<base href="https://first.example/" href="https://last.example/"><a href="actual">Actual</a>`, []string{"https://first.example/actual"}, []string{"Actual"}, 0},
		{"block-anchor-text", `<a href="/actual"><div>One</div><div>Two</div></a>`, []string{"http://public.example/actual"}, []string{"One Two"}, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			n, _, _ := testNetwork(t, textHandler(tc.body))
			p, err := read(t.Context(), "http://public.example/report", n)
			if err != nil || !p.Valid() {
				t.Fatal(p.Status, p.Reason, err)
			}
			var urls, texts []string
			for _, link := range p.Links {
				urls = append(urls, link.URL)
				texts = append(texts, link.Text)
			}
			if !reflect.DeepEqual(urls, tc.urls) || !reflect.DeepEqual(texts, tc.texts) || p.LinksOmitted != tc.omitted {
				t.Fatalf("wrong actual tree links %+v omitted=%d", p.Links, p.LinksOmitted)
			}
		})
	}
}

func TestExtractTreeMetadataAndAccessGates(t *testing.T) {
	cases := []struct {
		name, body, date string
		blocked          bool
	}{
		{"first-content", `<meta property="article:published_time" content="2026-12-01" content="2026-12-02"><p>Body.</p>`, "2026-12-01", false},
		{"conflicting-dates", `<meta property="article:published_time" content="2026-12-01"><time itemprop="datePublished" datetime="2026-12-02">Date</time><p>Body.</p>`, "", false},
		{"inert-dates", `<template><meta property="article:published_time" content="2026-12-01"></template><div hidden><time itemprop="datePublished" datetime="2026-12-02">Date</time></div><p>Body.</p>`, "", false},
		{"self-close-json-paywall", `<script type="application/ld+json"/>{"isAccessibleForFree":false}</script><p>Body.</p>`, "", true},
		{"inert-json-paywall", `<template><script type="application/ld+json">{"isAccessibleForFree":false}</script></template><p>Body.</p>`, "", false},
		{"first-input-password", `<p>Body.</p><input type="password" type="text">`, "", true},
		{"first-input-text", `<p>Body.</p><input type="text" type="password">`, "", false},
		{"self-close-captcha", `<form class="captcha"/><p>Body.</p></form>`, "", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			n, _, _ := testNetwork(t, textHandler(tc.body))
			p, err := read(t.Context(), "http://public.example/report", n)
			if tc.blocked {
				if !errors.Is(err, publicwebcontract.ErrBlocked) || p.Valid() {
					t.Fatalf("access gate bypassed %s %v", p.Status, err)
				}
				return
			}
			if err != nil || !p.Valid() {
				t.Fatal(p.Status, p.Reason, err)
			}
			if tc.date == "" && p.Publication != nil || tc.date != "" && (p.Publication == nil || p.Publication.Value != tc.date) {
				t.Fatalf("publication changed %+v", p.Publication)
			}
		})
	}
}

func TestExtractHTMLTreeResourceLimits(t *testing.T) {
	cases := []struct{ name, body string }{
		{"element-budget", strings.Repeat(`<span></span>`, maxHTMLElements+1) + `<p>Body.</p>`},
		{"tree-depth", strings.Repeat(`<div>`, maxHTMLDepth+1) + `Body.` + strings.Repeat(`</div>`, maxHTMLDepth+1)},
		{"token-budget", strings.Repeat(`<!---->`, maxHTMLTokens+1) + `<p>Body.</p>`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			n, _, _ := testNetwork(t, textHandler(tc.body))
			p, err := read(t.Context(), "http://public.example/limits", n)
			if !errors.Is(err, publicwebcontract.ErrLimited) || p.Valid() || p.Complete || !p.Truncated || p.Reason != "extracted_text" {
				t.Fatalf("unbounded or silent truncation: %s/%s %v", p.Status, p.Reason, err)
			}
		})
	}
}

func TestFeedImageCandidateComesFromSafeHeadMetadata(t *testing.T) {
	const prefix = "https://primary.example.org/"
	for _, entry := range []struct {
		html  string
		image string
	}{
		{`<head><meta property="og:image" content="/images/original.png"></head>`, prefix + "images/original.png"},
		{`<head><meta property="og:image" content="http://cards.example.org/private.png"><meta name="twitter:image" content="/fresh.jpg"></head>`, prefix + "fresh.jpg"},
		{`<head><meta property="og:image" content="https://cards.example.org/address.png?token=private"></head>`, ""},
		{`<head><meta property="og:image" content="https://host.internal/logo.png"></head>`, ""},
		{`<head></head><body><meta property="og:image" content="/untrusted-body.png"></body>`, ""},
	} {
		page, err := extract([]byte("<html>"+entry.html+"<p>Primary article facts.</p></html>"), "text/html", prefix+"article")
		if err != nil || page.cover != entry.image {
			t.Errorf("cover claim %q: got %q want %q, error %v", entry.html, page.cover, entry.image, err)
		}
	}
}

// Reproduce a paper/blog page with hundreds of tiny navigation, table and
// repository-card lines that used to exhaust the paragraph budget.
func TestDenseHTMLPreservesCompleteArticleAndLimits(t *testing.T) {
	nav := "<nav>" + strings.Repeat("<li>menu</li>", 140) + "</nav>"
	table := "<table>" + strings.Repeat("<tr><td>model</td><td>size</td></tr>", 120) + "</table>"
	body := nav + "<main><p>Original introduction.</p>" + table + "<p>结论 verified.</p></main>"
	n, _, _ := testNetwork(t, textHandler(body))
	p, err := read(t.Context(), "http://public.example/blog", n)
	if err != nil || !p.Valid() || p.Truncated || p.ResponseDigest != publicwebcontract.Digest([]byte(body)) {
		t.Fatalf("incomplete capture %s/%s: %v", p.Status, p.Reason, err)
	}
	var lines []string
	for _, part := range p.Paragraphs {
		lines = append(lines, strings.Split(part.Text, "\n")...)
	}
	want := strings.Repeat("menu\n", 140) + "Original introduction.\n" + strings.Repeat("model\nsize\n", 120) + "结论 verified."
	if strings.Join(lines, "\n") != want || strings.Contains(pageText(p), "model size") {
		t.Fatal("lost or fused separate lines")
	}
	for _, tail := range []string{
		"<div>" + strings.Repeat("a", publicwebcontract.MaxBodyBytes) + "</div>",
		strings.Repeat("<p>real paragraph</p>", publicwebcontract.MaxParagraphs+1),
	} {
		n, _, _ := testNetwork(t, textHandler(body+tail))
		page, e := read(t.Context(), p.URL, n)
		if e != nil || !page.Valid() || !page.Truncated || page.Complete || page.ResponseDigest != publicwebcontract.Digest([]byte(body+tail)) || !strings.Contains(pageText(page), "结论 verified.") {
			t.Fatal("bad partial capture", page.Status, page.Reason, e)
		}
		if _, e := extract([]byte(body+tail+"<input type=password>"), "text/html", p.URL); !errors.Is(e, publicwebcontract.ErrBlocked) {
			t.Fatal("missed late gate", e)
		}
	}
}
