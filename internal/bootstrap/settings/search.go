package settings

import (
	"context"
	"errors"
	"io/fs"
	"net/url"
	"strings"
	"time"

	"github.com/dearsprout/sprout/extensions"
	"github.com/dearsprout/sprout/internal/adapters/search/arxiv"
	"github.com/dearsprout/sprout/internal/adapters/search/baidu"
	"github.com/dearsprout/sprout/internal/adapters/search/gdelt"
	"github.com/dearsprout/sprout/internal/adapters/search/github"
	"github.com/dearsprout/sprout/internal/adapters/search/hn"
	"github.com/dearsprout/sprout/internal/adapters/search/perplexity"
	"github.com/dearsprout/sprout/internal/adapters/search/rss"
	"github.com/dearsprout/sprout/internal/adapters/search/searxng"
	"github.com/dearsprout/sprout/internal/adapters/search/tavily"
	"github.com/dearsprout/sprout/internal/adapters/search/wikipedia"
	"github.com/dearsprout/sprout/internal/bootstrap/roles"
	"github.com/dearsprout/sprout/internal/capabilities/web"
	"github.com/dearsprout/sprout/internal/features/assistant"
	promptdata "github.com/dearsprout/sprout/internal/features/prompts/contract"
	productsecurity "github.com/dearsprout/sprout/internal/features/safeguards"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/registry"
	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/engine/external"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	review "github.com/dearsprout/sprout/internal/security/review"
	"github.com/dearsprout/sprout/internal/shared/publicweb"
)

// The same registry generation owns both agents and engines. No refresh can
// publish a partially built source list or modify an in-flight query.
type builtinFS struct{}

func (builtinFS) Open(path string) (fs.File, error) {
	if path == "search-sources" || strings.HasPrefix(path, "search-sources/") {
		return extensions.SearchSources.Open(path)
	}
	return assistant.BuiltinAgents.Open(path)
}

type SearchDeps struct {
	Store web.Store
	Send  web.Transport
}

func (d SearchDeps) build(defs []web.SourceDef, secrets map[string]string) (*web.Service, error) {
	factories := map[string]web.Factory{
		"gdelt":      gdelt.New,
		"hn":         hn.New,
		"github":     github.New,
		"wikipedia":  wikipedia.New,
		"searxng":    searxng.New,
		"tavily":     tavily.New,
		"baidu":      baidu.New,
		"perplexity": perplexity.New,
		"arxiv":      arxiv.New,
		"rss":        rss.New,
	}
	s := &web.Service{Store: d.Store, Subscription: func(def web.SourceDef) web.Engine { return rss.New(def, "", d.Send) }}
	for _, def := range defs {
		if !def.Active() {
			continue
		}
		if def.Engine == "runtime" {
			s.Runtime = &def
			continue
		}
		newEngine := factories[def.Engine]
		if newEngine == nil {
			return nil, errors.New("unknown search engine")
		}
		key := secrets[def.Secret]
		if def.Secret != "" && key == "" {
			return nil, errors.New("missing search source secret")
		}
		s.Sources = append(s.Sources, web.Source{Def: def, Engine: newEngine(def, key, d.Send)})
	}
	return s, nil
}

const SearchConcurrency = 4

type LiveSearch struct {
	Current *registry.Live[assembled]
	Judge   review.InjectionReviewer
	Screen  func(context.Context, string, map[string]string) error
	Observe llm.Observer
	Slots   chan struct{}
}

func (s LiveSearch) Available(vertical string) bool {
	return s.Current.Load().search.Available(vertical)
}

func (s LiveSearch) AvailableForWork(w workdata.Work) bool {
	catalog := s.Current.Load()
	if catalog.search.Available("") {
		return true
	}
	if catalog.search.Runtime == nil {
		return false
	}
	name := catalog.Agents[roles.Key(w)].Agent.Model.Runtime
	if w.Resume != nil && w.Resume.Cursor.Runtime != "" {
		name = w.Resume.Cursor.Runtime
	}
	if name == "" || name == "builtin" {
		return false
	}
	_, ok := catalog.Routes.Driver(name).(external.SearchDriver)
	return ok
}

func (s LiveSearch) Search(ctx context.Context, q web.Query) (web.Response, error) {
	service := s.Current.Load().search
	// The driver map belongs to this run, including on approval resume.
	// Never resolve the current default role or accept a model from the tool.
	cp := agent.Current(ctx).Cursor
	runtime, model := cp.Runtime, cp.Model
	drivers, _ := ctx.Value(ReviewDriverKey{}).(map[string]external.Driver)
	driver, ok := drivers[runtime].(external.SearchDriver)
	if service.Runtime != nil && ok && runtime != "" && runtime != "builtin" && model != "" {
		system := promptdata.Resolve(ctx, "browser/runtime-search")
		scope := publicweb.Digest([]byte(runtime + "\x00" + model + "\x00" + system))
		service = service.WithRuntime(web.RuntimeEngine{Scope: scope, Slots: s.Slots, EngineFunc: func(ctx context.Context, q web.Query) ([]web.Result, error) {
			return s.runtimeSearch(ctx, driver, runtime, model, system, q)
		}})
	}
	return productsecurity.Searcher(s.Judge, service).Search(ctx, q)
}

// The CLI owns the authenticated HTTP connection. Project the outbound
// query into a review-only URI so the same URL/header policy sees its text.
// No credentials, conversation history, or user profile enter the request.
func (s LiveSearch) runtimeSearch(ctx context.Context, driver external.SearchDriver, runtime, model, system string, q web.Query) ([]web.Result, error) {
	params := url.Values{"q": {q.Query}, "language_code": {q.LanguageCode}, "time_sensitivity": {q.TimeSensitivity}}
	if !q.Since.IsZero() {
		params.Set("since", q.Since.Format(time.RFC3339Nano))
	}
	if !q.Until.IsZero() {
		params.Set("until", q.Until.Format(time.RFC3339Nano))
	}
	if s.Screen == nil || s.Screen(ctx, "runtime://web-search?"+params.Encode(), nil) != nil {
		return nil, publicweb.ErrBlocked
	}
	req := external.SearchRequest{Model: model, System: system, Query: external.SearchQuery{
		Query: q.Query, Language: q.LanguageCode, Since: q.Since, Until: q.Until, TimeSensitivity: q.TimeSensitivity, Limit: q.Limit,
	}}
	start := time.Now()
	res, err := driver.Search(ctx, req)
	if res.Submitted {
		q.ReportRuntimeCounts(res.ModelResults, len(res.Results), res.SearchActions)
		if s.Observe != nil {
			s.Observe(llm.Call{Provider: RuntimeKey(runtime), Model: model, Category: "browser.search", Duration: time.Since(start), Usage: res.Usage, Failed: err != nil})
		}
	}
	switch {
	case errors.Is(err, external.NotLoggedIn):
		return nil, web.ErrLogin
	case errors.Is(err, external.Quota):
		return nil, web.ErrQuota
	case errors.Is(err, external.SearchInvalid):
		return nil, web.ErrInvalidResponse
	case err != nil:
		return nil, err
	}
	hits := make([]web.Result, 0, len(res.Results))
	for _, h := range res.Results {
		hits = append(hits, web.Result{URL: h.URL, Title: h.Title, PublishedAt: h.PublishedAt, Snippet: h.Snippet})
	}
	return hits, nil
}
