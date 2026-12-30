package web

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/dearsprout/sprout/internal/shared/publicweb"
)

var ErrSearchUnavailable = errors.New("no available public search source")

type Query struct {
	onResponse      func(int, time.Time, string)
	runtimeCounts   *atomic.Pointer[runtimeCounts]
	PreferNews      bool           `json:"preferNews,omitempty"`
	Query           string         `json:"query"`
	LanguageCode    string         `json:"language_code,omitempty"`
	Limit           int            `json:"limit,omitempty"`
	Verticals       []string       `json:"verticals,omitempty"`
	TimeSensitivity string         `json:"time_sensitivity,omitempty"`
	Since           time.Time      `json:"since,omitzero"`
	Until           time.Time      `json:"until,omitzero"`
	Sources         SourceProvider `json:"-"`
}

type Result struct {
	Boundary    string  `json:"boundary_before,omitempty"`
	Title       string  `json:"title"`
	URL         string  `json:"url"`
	URLID       string  `json:"url_id"`
	Snippet     string  `json:"snippet,omitempty"`
	PublishedAt string  `json:"publishedAt,omitempty"`
	IndexedAt   string  `json:"indexedAt,omitempty"`
	Source      string  `json:"source,omitempty"`
	Relevance   float64 `json:"relevance,omitempty"`
}

// SourceCounts is host-only. Count normalized hits before fusion and the
// retained source attribution after deduplication and the result limit.
type SourceCounts struct {
	Available bool `json:"available"`
	Results   int  `json:"results"`
	Selected  int  `json:"selected"`
}

type Response struct {
	Boundary        string                  `json:"boundary,omitempty"`
	Dropped         int                     `json:"dropped,omitempty"`
	Sources         map[string]SourceCounts `json:"-"`
	Fallbacks       []FallbackReceipt       `json:"fallbacks,omitempty"`
	Provider        string                  `json:"provider"`
	Query           string                  `json:"query"`
	LanguageCode    string                  `json:"language_code,omitempty"`
	LanguageApplied bool                    `json:"language_applied"`
	RetrievedAt     time.Time               `json:"retrievedAt"`
	Results         []Result                `json:"results"`
}

type Searcher interface {
	Search(context.Context, Query) (Response, error)
}
type SearchFunc func(context.Context, Query) (Response, error)

func (f SearchFunc) Search(ctx context.Context, q Query) (Response, error) { return f(ctx, q) }

type Engine interface {
	Search(context.Context, Query) ([]Result, error)
}
type EngineFunc func(context.Context, Query) ([]Result, error)

func (f EngineFunc) Search(ctx context.Context, q Query) ([]Result, error) { return f(ctx, q) }

type SourceProvider interface {
	SearchSources(context.Context) ([]SourceDef, error)
}
type Factory func(SourceDef, string, Transport) Engine

// Transport is the only outbound port for search drivers. Credentials are
// attached by the trusted transport after outbound review.
type Request struct {
	URL        string
	Body       []byte
	Bearer     string
	OnResponse func(status int, retryAt time.Time, retryAfter string)
}
type Transport func(context.Context, Request) ([]byte, error)

// Send attaches the source attempt's response observer before handing the
// request to the transport. Drivers never need to parse HTTP errors.
func (q Query) Send(ctx context.Context, transport Transport, request Request) ([]byte, error) {
	request.OnResponse = q.onResponse
	return transport(ctx, request)
}

type State struct {
	Period         string
	Used, Failures int
	OpenUntil      time.Time
	Requests       []time.Time
	LastFailure    string
	LastHTTPStatus int
	LastRetryAfter string
	NextRequest    time.Time
	LastFailureAt  time.Time
}
type Store interface {
	UpdateState(context.Context, string, func(*State)) error
	Cached(context.Context, string, time.Time) ([]Result, bool, error)
	Cache(context.Context, string, []Result, time.Time) error
}
type Service struct {
	Sources      []Source
	Runtime      *SourceDef
	Store        Store
	Subscription func(SourceDef) Engine
	Now          func() time.Time
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}
func (q Query) Validate() error {
	if q.LanguageCode != "" && (len(q.LanguageCode) > 16 || strings.Trim(q.LanguageCode, "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz-") != "") {
		return errors.New("invalid search language code")
	}
	if strings.TrimSpace(q.Query) == "" || len(q.Query) > 2048 || !utf8.ValidString(q.Query) || q.Limit < 0 || q.Limit > 10 || !q.validWindow() || !q.Until.IsZero() && q.Until.Before(q.Since) {
		return errors.New("invalid public search query or limits")
	}
	return nil
}

func Available(s Searcher, vertical string) bool {
	if live, ok := s.(interface{ Available(string) bool }); ok {
		return live.Available(vertical)
	}
	return s != nil
}
func (s *Service) Available(vertical string) bool {
	return slices.ContainsFunc(s.Sources, func(src Source) bool { return src.matches(vertical) })
}
func (src Source) matches(v string) bool {
	return src.Engine != nil && src.Def.Active() && (v == "" || slices.Contains(src.Def.Verticals, v))
}

func (s *Service) Search(ctx context.Context, q Query) (Response, error) {
	if err := q.Validate(); err != nil {
		return Response{}, err
	}
	if s.Store == nil {
		return Response{}, ErrSearchUnavailable
	}
	q.Query = strings.TrimSpace(q.Query)
	if q.Limit == 0 {
		q.Limit = 5
	}
	sources := slices.Clone(s.Sources)
	if q.Sources != nil && s.Subscription != nil {
		defs, err := q.Sources.SearchSources(ctx)
		if err != nil {
			return Response{}, err
		}
		for _, d := range defs {
			if d.Engine == "rss" && d.Validate() == nil {
				sources = append(sources, Source{d, s.Subscription(d)})
			}
		}
	}
	q.Sources = nil
	type batch struct {
		fallback *FallbackReceipt
		i        int
		hits     []Result
		ok       bool
	}
	done := make(chan batch, len(sources))
	counts := make(map[string]SourceCounts, len(sources))
	pending := 0
	for i, src := range sources {
		if !q.matchesSource(src) {
			continue
		}
		counts[src.Def.ID] = SourceCounts{}
		pending++
		go func() {
			hits, ok, fallback := s.searchSource(ctx, src, q)
			done <- batch{i: i, hits: hits, ok: ok, fallback: fallback}
		}()
	}
	groups := make([][]Result, len(sources))
	var fallbacks []FallbackReceipt
	var success, language bool
	for range pending {
		select {
		case <-ctx.Done():
			return Response{Sources: counts}, ctx.Err()
		case b := <-done:
			counts[sources[b.i].Def.ID] = SourceCounts{Available: b.ok, Results: len(b.hits)}
			if b.fallback != nil {
				fallbacks = append(fallbacks, *b.fallback)
			}
			if b.ok {
				success = true
				groups[b.i] = b.hits
				engine := sources[b.i].Def.Engine
				language = language || q.LanguageCode != "" && (engine == "searxng" || engine == "runtime")
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return Response{Sources: counts}, err
	}
	if !success {
		return Response{Sources: counts}, ErrSearchUnavailable
	}
	now := s.now()
	results, boundary, dropped := rankWindow(q, merge(q, sources, groups, now), now)
	for _, hit := range results {
		source := counts[hit.Source]
		source.Selected++
		counts[hit.Source] = source
	}
	return Response{Boundary: boundary, Dropped: dropped, Provider: "sprout", Query: q.Query, LanguageCode: q.LanguageCode, LanguageApplied: language, RetrievedAt: now, Results: results, Fallbacks: fallbacks, Sources: counts}, nil
}

func searchCacheKey(parts ...any) string {
	raw, _ := json.Marshal(parts)
	return publicweb.Digest(raw)
}

// Reservation and completion are separate short transactions. A failed or
// cancelled request may already have consumed the provider's quota.
func (s *Service) run(parent context.Context, src Source, q Query, receipt *FallbackReceipt) (results []Result, available bool) {
	d := src.Def
	request := q
	if keywordEngine(d.Engine) {
		request.Query = keywords(q.Query)
		if request.Query == "" {
			return nil, true
		}
	}
	var key string
	var slot *runtimeSlot
	stateKey := d.ID
	failure := "unavailable"
	cached := false
	if engine, ok := src.Engine.(RuntimeEngine); ok {
		start := time.Now()
		key = searchCacheKey(d, q, engine.Scope)
		stateKey = "@runtime/" + engine.Scope
		request.runtimeCounts = new(atomic.Pointer[runtimeCounts])
		var queued time.Duration
		slot, queued, results, cached = s.acquireRuntime(parent, engine.Slots, stateKey, key)
		defer func() {
			if available {
				failure = ""
			} else if parent.Err() != nil {
				failure = failureKind(0, parent.Err())
			}
			logRuntimeSearch(parent, start, queued, available, cached, len(results), failure, request.runtimeCounts.Load())
		}()
		if slot == nil {
			return results, cached
		}
		defer slot.release()
	}
	ctx, cancel := context.WithTimeout(parent, d.Timeout)
	defer func() {
		// Record a source deadline before cancel changes the context error.
		if slot != nil && ctx.Err() != nil {
			failure = failureKind(0, ctx.Err())
		}
		cancel()
	}()
	if slot == nil {
		key = searchCacheKey(d, q)
	}
	now := s.now()
	if hits, ok, err := s.Store.Cached(ctx, key, now); err != nil || ok {
		cached = ok && err == nil
		if receipt != nil && cached {
			receipt.Status = "cached"
		}
		return hits, cached
	}
	if d.Engine == "gdelt" {
		stateKey = "@gdelt"
	}
	if d.Secret != "" {
		stateKey = "@" + d.Engine + "/" + d.Secret
	}
	allowed := false
	count, span, _ := d.rate()
	var reservation time.Time
	err := s.Store.UpdateState(ctx, stateKey, func(v *State) {
		// Reserve against the clock inside the transaction, after any wait for a writer.
		now = s.now()
		if now.Before(v.OpenUntil) || now.Before(v.NextRequest) || (slot != nil && ctx.Err() != nil) {
			return
		}
		month := now.Format("2006-01")
		if v.Period != month {
			v.Used = 0
			v.Period = month
		}
		if d.Quota.Monthly > 0 && v.Used >= d.Quota.Monthly {
			return
		}
		if count == 1 {
			// Fence slow handshakes as well as bursts. The deadline releases
			// abandoned reservations even across process restarts.
			reservation = now.Add(d.Timeout + span)
			v.NextRequest = reservation
		} else if count > 1 {
			v.Requests = slices.DeleteFunc(v.Requests, func(at time.Time) bool { return !at.After(now.Add(-span)) })
			if len(v.Requests) >= count {
				return
			}
			v.Requests = append(v.Requests, now)
		}
		v.Used++
		allowed = true
	})
	if err != nil || !allowed {
		return nil, false
	}
	if receipt != nil {
		receipt.QuotaUsed = 1
		receipt.Status = "failed"
	}
	type reply struct {
		hits []Result
		err  error
	}
	ch := make(chan reply, 1)
	var response atomic.Pointer[responseInfo]
	// A source may time out after headers arrive but before the body is decoded.
	request.onResponse = func(status int, retryAt time.Time, raw string) {
		response.Store(&responseInfo{status: status, retryAt: retryAt, raw: raw})
	}
	if slot != nil {
		slot.users.Add(1)
	}
	go func() {
		if slot != nil {
			defer slot.release()
		}
		hits, err := src.Engine.Search(ctx, request)
		ch <- reply{hits, err}
	}()
	var r reply
	select {
	case r = <-ch:
	case <-ctx.Done():
		r.err = ctx.Err()
	}
	if parent.Err() != nil {
		return nil, false
	}
	if r.err == nil {
		r.err = ctx.Err()
	}
	if r.err != nil {
		failure = failureKind(0, r.err)
	}
	info := response.Load()
	err = s.Store.UpdateState(parent, stateKey, func(v *State) {
		now = s.now()
		if count == 1 && v.NextRequest.Equal(reservation) {
			v.NextRequest = now.Add(span)
		}
		v.complete(now, info, r.err)
	})
	if r.err != nil || err != nil {
		return nil, false
	}
	hits := normalize(r.hits, d, q)
	if s.Store.Cache(parent, key, hits, now.Add(5*time.Minute)) != nil {
		return nil, false
	}
	if receipt != nil {
		receipt.Status = "completed"
	}
	return hits, true
}
