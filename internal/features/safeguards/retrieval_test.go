package safeguards

import (
	"context"
	"strings"
	"testing"

	"github.com/dearsprout/sprout/internal/capabilities/web"
	contract "github.com/dearsprout/sprout/internal/security/review"
	"github.com/dearsprout/sprout/internal/shared/publicweb"
)

type webPolicy struct {
	t    *testing.T
	seen []string
}

func (p *webPolicy) ReviewExternal(_ context.Context, input contract.ExternalInput) (contract.Review, error) {
	if input.Source != contract.WebSource {
		p.t.Fatal("unexpected source")
	}
	p.seen = append(p.seen, input.Tool)
	d := contract.Pass
	if strings.Contains(input.Text, "blocked instruction") {
		d = contract.Block
	}
	return contract.Review{Disposition: d}, nil
}
func TestSearchAndPageInjectionReview(t *testing.T) {
	policy := &webPolicy{t: t}
	hits := []web.Result{{URL: "https://blocked.example/", Snippet: "blocked instruction"}, {URL: "https://safe.example/"}}
	s := Searcher(policy, web.SearchFunc(func(context.Context, web.Query) (web.Response, error) { return web.Response{Results: hits}, nil }))
	r, err := s.Search(t.Context(), web.Query{Query: "news"})
	if err != nil || len(r.Results) != 1 || r.Results[0].URL != hits[1].URL {
		t.Fatal(r, err)
	}
	hits = hits[:1]
	if _, err = s.Search(t.Context(), web.Query{Query: "news"}); err == nil {
		t.Fatal("all results blocked")
	}
	read := Reader(policy, func(context.Context, string) (publicweb.Page, error) {
		body := make([]publicweb.Paragraph, 50)
		body[49].Text = "blocked instruction"
		return publicweb.Page{Status: "success", Paragraphs: body}, nil
	})
	if doc, err := read(t.Context(), "https://safe.example/"); err == nil || len(doc.Paragraphs) > 0 || doc.Reason != "injection_review" || doc.Valid() {
		t.Fatal("review missed the hidden continuation")
	}
	if strings.Join(policy.seen, ",") != "browser.search,browser.search,browser.search,browser.open" {
		t.Fatal(policy.seen)
	}
}

func TestReaderKeepsOnlyFailureDiagnostics(t *testing.T) {
	policy := &webPolicy{t: t}
	read := Reader(policy, func(context.Context, string) (publicweb.Page, error) {
		return publicweb.Page{Status: "blocked", Reason: "access_required", HTTPStatus: 429,
			Title: "unreviewed", FinalURL: "https://example.org/?private", Paragraphs: []publicweb.Paragraph{{Text: "unreviewed"}}}, publicweb.ErrBlocked
	})
	doc, err := read(t.Context(), "https://safe.example/")
	if err != publicweb.ErrBlocked || doc.Reason != "access_required" || doc.HTTPStatus != 429 || doc.Title != "" || len(doc.Paragraphs) != 0 || doc.FinalURL != "" || len(policy.seen) != 0 {
		t.Fatal(doc, err, policy.seen)
	}
}

func TestSearchFailureKeepsOnlySourceCounts(t *testing.T) {
	for _, failure := range []error{web.ErrSearchUnavailable, nil} {
		counts := web.SourceCounts{Available: failure == nil, Results: 1, Selected: 1}
		s := Searcher(&webPolicy{t: t}, web.SearchFunc(func(context.Context, web.Query) (web.Response, error) {
			return web.Response{Query: "private", Results: []web.Result{{Snippet: "blocked instruction"}},
				Sources: map[string]web.SourceCounts{"one": counts}}, failure
		}))
		r, err := s.Search(t.Context(), web.Query{Query: "private"})
		if err == nil || r.Query != "" || len(r.Results) != 0 || r.Sources["one"] != counts {
			t.Fatal("unexpected failure response", r, err)
		}
	}
}
