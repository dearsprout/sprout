package publicweb

import (
	"strings"
	"testing"

	web "github.com/dearsprout/sprout/internal/shared/publicweb"
)

// Release page layout of a code host, with invented text: metadata and
// navigation repeat the notes, the notes themselves sit in main without an article.
func TestReleasePageKeepsNotesInArticleRegion(t *testing.T) {
	const page = `<html><head><title>Release v1.2.3 · example/widget</title><meta property="og:description" content="What&#39;s New: v1.2.3 Renderer Fix for Tablets" /></head><body>
<header><nav aria-label="Global"><a href="/features">Features</a></nav></header>
<main id="repo"><nav aria-label="Breadcrumbs"><a href="/example">example</a><a href="/example/widget">widget</a></nav><nav aria-label="Repository"><ul><li><a href="/issues">Issues</a></li></ul></nav>
<div class="box"><h1>v1.2.3</h1><a href="/releases/latest">Latest</a><div class="markdown-body"><h2>🔥 What&#39;s New: v1.2.3</h2><p>A patch release on top of v1.2.2.</p>
<ul><li><p><strong>Renderer Fix for Tablets</strong> (<a href="/pull/41">#41</a>): Redraws after rotation.</p></li><li><p><strong>Source Build Fix</strong>: Corrected a syntax error (<code>E2059</code>) in <code>src/engine.c</code>.</p></li></ul></div>
<div><h3>Assets</h3><ul><li><a href="/widget.zip">widget.zip</a></li></ul></div></div></main>
<footer role="contentinfo"><nav aria-label="Footer"><a href="/terms">Terms</a></nav></footer></body></html>`
	n, _, _ := testNetwork(t, textHandler(page))
	p, err := read(t.Context(), "http://code.example/example/widget/releases/tag/v1.2.3", n)
	if err != nil || !p.Valid() {
		t.Fatal(err, p.Status, p.Reason)
	}
	for _, needle := range []string{"What's New: v1.2.3", "Renderer Fix for Tablets", "Source Build Fix"} {
		found := false
		for _, part := range p.Paragraphs {
			if part.Region == web.Article && strings.Contains(part.Text, needle) {
				found = true
			}
		}
		if !found {
			t.Error("missing from article region:", needle)
		}
	}
}

func TestArticleRegionsExcludeRelatedAndChrome(t *testing.T) {
	html := `<nav>Gemma release</nav><main><article><h1>Release</h1><p>Original fixes.</p><div class="related-articles"><article>Gemma teaser</article></div><aside>More Gemma</aside></article></main><footer>Gemma</footer>`
	n, _, _ := testNetwork(t, textHandler(html))
	p, err := read(t.Context(), "http://publisher.example/release", n)
	if err != nil || !p.Valid() {
		t.Fatal(err)
	}
	if len(p.Paragraphs) != 6 || p.Paragraphs[2].Text != "Original fixes." || p.Paragraphs[2].Region != web.Article {
		t.Fatal(p.Paragraphs)
	}
}
