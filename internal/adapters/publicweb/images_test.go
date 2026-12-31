package publicweb

import "testing"

func TestPageImageCandidates(t *testing.T) {
	page, err := extract([]byte(`<html><head><meta property="og:image" content="/a.jpg"><meta name="twitter:image" content="/a.jpg"><meta property="og:image" content="/b.jpg"><meta property="og:image" content="data:image/png,broken"></head><body><p>Weekend travel notes and photographs.</p></body></html>`), "text/html", "https://example.org/news")
	if err != nil || page.cover != "https://example.org/a.jpg" || len(page.extraImages) != 1 || page.extraImages[0] != "https://example.org/b.jpg" {
		t.Fatalf("%v %+v", err, page)
	}
}
