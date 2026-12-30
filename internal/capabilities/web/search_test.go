package web

import (
	"context"
	"errors"
	"github.com/dearsprout/sprout/internal/shared/publicweb"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type memory struct {
	sync.Mutex
	states map[string]State
}

func (m *memory) UpdateState(_ context.Context, id string, update func(*State)) error {
	m.Lock()
	defer m.Unlock()
	if m.states == nil {
		m.states = map[string]State{}
	}
	v := m.states[id]
	update(&v)
	m.states[id] = v
	return nil
}
func (*memory) Cached(context.Context, string, time.Time) ([]Result, bool, error) {
	return nil, false, nil
}
func (*memory) Cache(context.Context, string, []Result, time.Time) error { return nil }

func source(id string, fn EngineFunc) Source {
	return Source{SourceDef{ID: id, Engine: "hn", Weight: 1, Verticals: []string{"news"}, Timeout: time.Second}, fn}
}
func TestWeightedRRFCanonicalFreshnessAndVertical(t *testing.T) {
	one := func(hits ...Result) EngineFunc {
		return func(context.Context, Query) ([]Result, error) { return hits, nil }
	}
	hit := func(address string) Result { return Result{URL: address, PublishedAt: "2026-12-10"} }
	a := source("a", one(hit("https://a.org"), hit("https://B.org:443/x?utm_medium=email&x=1#top"), hit("https://a.org/"), Result{URL: "https://old.org", PublishedAt: "2026-10-01"}, Result{URL: "https://undated.org"}))
	b := source("b", one(hit("https://c.org"), hit("https://b.org/x?x=1")))
	b.Def.Weight = 2
	c := source("c", one(hit("https://excluded.org")))
	c.Def.Verticals = []string{"tech"}
	s := Service{Sources: []Source{a, b, c}, Store: &memory{}, Now: func() time.Time { return time.Date(2026, 12, 16, 0, 0, 0, 0, time.UTC) }}
	got, e := s.Search(t.Context(), Query{Query: "test", Verticals: []string{"news"}, Since: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)})
	if e != nil || len(got.Results) != 3 || got.Results[0].URL != "https://b.org/x?x=1" || got.Results[1].Source != "b" || got.Results[0].URLID != SourceID(got.Results[0].URL) {
		t.Fatal(got, e)
	}
}
func TestConcurrentQuotaRateTimeoutAndBreaker(t *testing.T) {
	var calls atomic.Int32
	now := time.Now()
	fail := source("f", func(context.Context, Query) ([]Result, error) { calls.Add(1); return nil, errors.New("failed") })
	s := Service{Sources: []Source{fail}, Store: &memory{}, Now: func() time.Time { return now }}
	q := Query{Query: "q"}
	for range 5 {
		if _, e := s.Search(t.Context(), q); !errors.Is(e, ErrSearchUnavailable) {
			t.Fatal(e)
		}
	}
	if calls.Load() != 3 {
		t.Fatal(calls.Load())
	}
	now = now.Add(2 * time.Minute)
	_, _ = s.Search(t.Context(), q)
	if calls.Load() != 4 {
		t.Fatal("no probe")
	}
	paid := source("paid", func(context.Context, Query) ([]Result, error) { calls.Add(1); return nil, nil })
	paid.Def.Quota.Monthly = 1
	s.Sources = []Source{paid}
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() { _, _ = s.Search(t.Context(), q) })
	}
	wg.Wait()
	if calls.Load() != 5 {
		t.Fatal(calls.Load())
	}
	now = now.AddDate(0, 1, 0)
	_, _ = s.Search(t.Context(), q)
	if calls.Load() != 6 {
		t.Fatal("quota not reset")
	}
	paid.Def = SourceDef{ID: "gdelt1", Engine: "gdelt", Rate: "1/5s", Timeout: time.Second, Weight: 1}
	s.Sources = []Source{paid, paid}
	s.Sources[1].Def.ID = "gdelt2"
	for range 2 {
		_, _ = s.Search(t.Context(), q)
	}
	if calls.Load() != 7 {
		t.Fatal("gdelt limit", calls.Load())
	}
	release := make(chan struct{})
	defer close(release)
	slow := source("slow", func(context.Context, Query) ([]Result, error) {
		<-release
		return []Result{{URL: "https://late.org"}}, nil
	})
	slow.Def.Timeout = 10 * time.Millisecond
	fast := source("fast", func(context.Context, Query) ([]Result, error) { return []Result{{URL: "https://fast.org"}}, nil })
	s.Sources = []Source{slow, fast}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	got, e := s.Search(ctx, q)
	if e != nil || len(got.Results) != 1 || got.Results[0].Source != "fast" || len(got.Sources) != 2 || got.Sources["slow"].Available || got.Sources["fast"] != (SourceCounts{Available: true, Results: 1, Selected: 1}) {
		t.Fatal(got, e)
	}
}

func TestObservedOnlyLinksWindowsFindCitation(t *testing.T) {
	doc := publicweb.Page{Status: "success", URL: "https://example.org/", FinalURL: "https://publisher.org/story?utm_source=x", Links: []publicweb.Link{{Index: 1, URL: "https://linked.org/"}}, Paragraphs: []publicweb.Paragraph{{Text: "https://invented.org/"}}}
	for range 45 {
		doc.Paragraphs = append(doc.Paragraphs, publicweb.Paragraph{Text: "body"})
	}
	doc.Paragraphs[41].Text = "Needle"
	v, _ := Window(doc, "id", 0)
	if v.NextLine == nil || *v.NextLine != 40 || len(v.Paragraphs) != 40 {
		t.Fatal(v)
	}
	o := Observations{Opened: []View{v}}
	if _, e := o.Resolve(SourceID("https://invented.org/"), 0); e == nil {
		t.Fatal("unobserved URL")
	}
	if got, e := o.Resolve(v.URLID, 1); e != nil || got != "https://linked.org/" {
		t.Fatal(got, e)
	}
	if got, e := o.Citation(v.URLID); e != nil || got != "https://publisher.org/story" {
		t.Fatal(got, e)
	}
	hits, e := Find(doc, "need.e")
	if e != nil || len(hits) != 1 || hits[0].Index != 41 {
		t.Fatal(hits, e)
	}
	v, e = Window(doc, "id", hits[0].Index)
	if e != nil || v.Paragraphs[0].Text != "Needle" || v.NextLine != nil {
		t.Fatal(v, e)
	}
}

func TestSingleRequestRateWaitsForSlowResponseAcrossReporters(t *testing.T) {
	var calls atomic.Int32
	start := time.Now()
	var elapsed atomic.Int64
	entered, release := make(chan struct{}), make(chan struct{})
	src := source("news", func(ctx context.Context, _ Query) ([]Result, error) {
		if calls.Add(1) == 1 {
			close(entered)
			select {
			case <-release:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		return nil, nil
	})
	src.Def.Engine, src.Def.Rate, src.Def.Timeout = "gdelt", "1/6s", 20*time.Second
	s := Service{Sources: []Source{src}, Store: &memory{}, Now: func() time.Time { return start.Add(time.Duration(elapsed.Load()) * time.Second) }}
	query := func() { _, _ = s.Search(t.Context(), Query{Query: "news"}) }
	done := make(chan struct{})
	go func() { query(); close(done) }()
	<-entered
	elapsed.Store(10)
	var wg sync.WaitGroup
	for range 6 {
		wg.Go(query)
	}
	wg.Wait()
	close(release)
	<-done
	elapsed.Store(15)
	query()
	if calls.Load() != 1 {
		t.Fatal("overlap or premature retry", calls.Load())
	}
	elapsed.Store(16)
	query()
	if calls.Load() != 2 {
		t.Fatal("did not admit next query")
	}
}
