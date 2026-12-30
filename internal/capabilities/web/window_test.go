package web

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestSensitivityBandsAndNewsWindow(t *testing.T) {
	now := time.Date(2026, 12, 16, 20, 4, 0, 0, time.UTC)
	dateAt := func(n int) string { return now.AddDate(0, 0, -n).Format(time.DateOnly) }
	for _, days := range []int{3, 14, 90, 180} {
		q := Query{Query: "wetland", TimeSensitivity: fmt.Sprintf("recent_%dd", days), Limit: 3}
		s := Service{Store: &memory{}, Now: func() time.Time { return now }, Sources: []Source{source("test", func(context.Context, Query) ([]Result, error) {
			return []Result{
				{URL: "https://archive.org/undated", IndexedAt: dateAt(1)},
				{URL: "https://example.org/old", PublishedAt: dateAt(days + 1)},
				{URL: "https://example.org/edge", PublishedAt: dateAt(days)},
				{URL: "https://example.org/new", PublishedAt: dateAt(1)},
			}, nil
		})}}
		res, err := s.Search(t.Context(), q)
		if err != nil || len(res.Results) != 3 || res.Dropped != 0 || res.Boundary == "" || res.Results[2].Boundary != res.Boundary || res.Results[0].URLID != SourceID("https://example.org/edge") || res.Results[1].URL != "https://example.org/new" {
			t.Fatal(days, res, err)
		}
	}
	for _, v := range []string{"news", "weather", "sports", "finance"} {
		q := Query{Query: "wetland", Verticals: []string{v}, TimeSensitivity: "recent_3d", Limit: 4}
		old := []Result{{PublishedAt: dateAt(15)}, {IndexedAt: dateAt(1)}}
		hits, note, n := rankWindow(q, old, now)
		if len(hits) != 0 || n != 2 || !strings.Contains(note, "全部剔除") {
			t.Fatal(v, hits, note, n)
		}
		hits, note, n = rankWindow(q, append(old, Result{PublishedAt: dateAt(14)}), now)
		if len(hits) != 1 || n != 2 || hits[0].Boundary == "" || note == "" {
			t.Fatal(v, hits, note, n)
		}
	}
}

func TestDomainPageAfterFusionAndWindow(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	hit := func(host string, age int) Result {
		return Result{URL: "https://" + host + "/story", PublishedAt: now.AddDate(0, 0, -age).Format(time.DateOnly)}
	}
	a, b, c := hit("www.press.co.uk", 1), hit("cn.press.co.uk", 0), hit("press.co.uk", 0)
	old, other := hit("archive.org", 7), hit("other.co.uk", 2)
	hits := []Result{a, b, c, other, old}
	if n := rankDomains(hits, 3); n != 3 || !slices.Equal(hits, []Result{a, b, other, c, old}) {
		t.Fatal("unstable page or lost overflow", n, hits)
	}
	if n := rankDomains(hits[3:], 3); n != 2 {
		t.Fatal("next page lost a deferred result", n)
	}
	s := Service{Store: &memory{}, Now: func() time.Time { return now }, Sources: []Source{
		source("press", func(context.Context, Query) ([]Result, error) {
			return []Result{old, a, b, c, hit("old.press.co.uk", 6), hit("late.press.co.uk", 18)}, nil
		}),
		source("other", func(context.Context, Query) ([]Result, error) { return []Result{other}, nil }),
	}}
	s.Sources[0].Def.Weight = 10
	res, err := s.Search(t.Context(), Query{Query: "wetland", TimeSensitivity: "recent_3d", Verticals: []string{"news"}, Limit: 8})
	if err != nil || len(res.Results) != 4 || res.Dropped != 1 || res.Boundary == "" ||
		res.Results[2].URL != other.URL || res.Results[3].URL != old.URL || res.Results[3].Boundary != res.Boundary ||
		!strings.Contains(res.Boundary, "第4条起的1条") || res.Results[2].URLID != SourceID(other.URL) ||
		res.Sources["press"] != (SourceCounts{true, 6, 3}) || res.Sources["other"].Selected != 1 {
		t.Fatal(res, err)
	}
	// The first two placements are shared across subdomains and both age bands.
	if res.Results[0].RegistrableDomain() != "press.co.uk" || res.Results[1].RegistrableDomain() != "press.co.uk" {
		t.Fatal(res.Results)
	}
	s.Sources = []Source{source("one", func(context.Context, Query) ([]Result, error) {
		return []Result{a, b, c, other}, nil
	})}
	res, err = s.Search(t.Context(), Query{Query: "wetland", Limit: 3})
	if err != nil || len(res.Results) != 3 || res.Results[2].URL != other.URL || res.Dropped != 0 {
		t.Fatal("premature source limit", res, err)
	}
}
