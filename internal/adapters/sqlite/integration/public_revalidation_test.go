package integration_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	"github.com/dearsprout/sprout/internal/capabilities/web"
	"github.com/dearsprout/sprout/internal/shared/publicweb"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func TestProactiveRevalidationSeparatesRedirectAndFooterFromEvidence(t *testing.T) {
	s, ctx, w, packet := proactiveFixture(t)
	const article = "https://www.nature.com/articles/example"
	const suffix = "?error=cookies_not_supported&code="
	page := r20Page(t, "A measured result.")
	page.URL = article
	page.FinalURL = article + suffix + "11223344-5566-4788-99aa-bbccddeeff00"
	page.Redirects = []string{page.FinalURL}
	for i := 2; i <= web.WindowLines+1; i++ {
		page.Paragraphs = append(page.Paragraphs, publicweb.Paragraph{Index: i, Region: publicweb.Article, Text: fmt.Sprint(i)})
	}
	page.Paragraphs = append(page.Paragraphs, publicweb.Paragraph{Index: len(page.Paragraphs) + 1, Region: publicweb.Boilerplate, Text: "Journal navigation"})
	page.Seal()
	packet.Research, _ = r20Public(t, page)
	next := page
	next.RetrievedAt = time.Now().UTC()
	next.FinalURL = article + suffix + "22334455-6677-4899-aabb-ccddeeff0011"
	next.Redirects = []string{next.FinalURL}
	next.Paragraphs = slices.Clone(page.Paragraphs)
	next.Paragraphs[0].Region = publicweb.Main
	next.Paragraphs[len(next.Paragraphs)-1].Text = "New navigation"
	next.Paragraphs = append(next.Paragraphs, publicweb.Paragraph{Index: len(next.Paragraphs) + 1, Region: publicweb.Boilerplate, Text: "More journals"})
	next.Seal()
	current := next
	reads := 0
	s.SetPublicReader(func(_ context.Context, url string) (publicweb.Page, error) {
		reads++
		if url != article {
			t.Fatal("request address changed")
		}
		return current, nil
	})
	sqltest.Require(t, s.ValidateProactiveSources(ctx, w, packet))
	for name, mutate := range map[string]func(*publicweb.Page){
		"address": func(p *publicweb.Page) { p.URL += "/other" },
		"redirect": func(p *publicweb.Page) {
			p.FinalURL = article + "/other" + suffix + "22334455-6677-4899-aabb-ccddeeff0011"
		},
		"query":        func(p *publicweb.Page) { p.FinalURL += "&edition=2" },
		"title":        func(p *publicweb.Page) { p.Title += " revised" },
		"publication":  func(p *publicweb.Page) { p.Publication = &publicweb.Publication{Value: "2026-01-01", Evidence: "date"} },
		"body":         func(p *publicweb.Page) { p.Paragraphs[web.WindowLines].Text = "Retracted." },
		"removed body": func(p *publicweb.Page) { p.Paragraphs = p.Paragraphs[:web.WindowLines] },
		"first window": func(p *publicweb.Page) {
			p.Paragraphs[0] = publicweb.Paragraph{Index: 1, Region: publicweb.Boilerplate, Text: "Other."}
		},
	} {
		t.Run(name, func(t *testing.T) {
			current = next
			current.Paragraphs = slices.Clone(next.Paragraphs)
			mutate(&current)
			current.Redirects = []string{current.FinalURL}
			current.Seal()
			if !current.Valid() || !errors.Is(s.ValidateProactiveSources(ctx, w, packet), recorderr.ErrConflict) {
				t.Fatal("changed evidence accepted or fixture invalid")
			}
		})
	}
	current = next
	before := reads
	foreign := w
	foreign.SessionID = "other"
	if !errors.Is(s.ValidateProactiveSources(ctx, foreign, packet), recorderr.ErrInvalid) {
		t.Fatal("wrong session accepted")
	}
	sqltest.Require(t, s.DeleteMessage(ctx, w.SessionID, packet.Messages[0].ID))
	if !errors.Is(s.ValidateProactiveSources(ctx, w, packet), recorderr.ErrConflict) || reads != before {
		t.Fatal("deleted evidence allowed a public read")
	}
}
