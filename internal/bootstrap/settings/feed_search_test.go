package settings

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	webstore "github.com/dearsprout/sprout/internal/adapters/sqlite/web"
	"github.com/dearsprout/sprout/internal/capabilities/web"
	"github.com/dearsprout/sprout/internal/features/feed"
	"github.com/dearsprout/sprout/internal/registry"
)

func feedSearchStore(t *testing.T) web.Store {
	t.Helper()
	db, err := common.Open(t.Context(), t.TempDir()+"/search.db", nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err = db.Migrate(t.Context()); err != nil {
		t.Fatal(err)
	}
	return &webstore.WebStore{DB: db}
}

func builtinFeedSearch(t *testing.T, send web.Transport) *web.Service {
	t.Helper()
	catalog, err := registry.Load([]registry.Level{{Name: "builtin", FS: builtinFS{}}})
	if err != nil {
		t.Fatal(err)
	}
	service, err := (SearchDeps{Store: feedSearchStore(t), Send: send}).build(catalog.SearchSources(), nil)
	if err != nil {
		t.Fatal(err)
	}
	return service
}

func TestDatedQueriesByEngine(t *testing.T) {
	const topic = "MiniMax GPT-6.3 realtime speech"
	const query = "site:example.org " + topic + " December 26 to December 27 2026"
	store := feedSearchStore(t)
	for _, engine := range []string{"hn", "github", "arxiv", "gdelt", "wikipedia", "rss", "searxng", "tavily", "baidu", "perplexity"} {
		t.Run(engine, func(t *testing.T) {
			var request web.Request
			deps := SearchDeps{Store: store, Send: func(_ context.Context, in web.Request) ([]byte, error) {
				request = in
				if engine == "rss" || engine == "arxiv" {
					return []byte(`<feed/>`), nil
				}
				return []byte(`{"hits":[],"items":[],"articles":[],"query":{"search":[]},"results":[],"references":[]}`), nil
			}}
			def := web.SourceDef{ID: engine, Engine: engine, Timeout: time.Second, Weight: 1}
			if engine == "rss" || engine == "searxng" {
				def.Params.URL = "https://example.org/feed"
			}
			service, err := deps.build([]web.SourceDef{def}, nil)
			if err != nil {
				t.Fatal(err)
			}
			res, err := service.Search(t.Context(), web.Query{Query: query, TimeSensitivity: "recent_3d"})
			if err != nil || res.Query != query {
				t.Fatal(res, err)
			}
			u, err := url.Parse(request.URL)
			if err != nil {
				t.Fatal(err)
			}
			v := u.Query()
			switch engine {
			case "hn":
				if v.Get("query") != topic || !strings.HasPrefix(v.Get("numericFilters"), "created_at_i>=") {
					t.Fatal(v)
				}
			case "github":
				if !strings.HasPrefix(v.Get("q"), topic+" pushed:>=") {
					t.Fatal(v)
				}
			case "arxiv":
				if !strings.HasPrefix(v.Get("search_query"), "(all:"+topic+") AND submittedDate:[") {
					t.Fatal(v)
				}
			case "gdelt":
				if v.Get("query") != topic || v.Get("timespan") != "3d" {
					t.Fatal(v)
				}
			case "wikipedia":
				if v.Get("srsearch") != topic {
					t.Fatal(v)
				}
			case "rss":
				if request.URL != def.Params.URL || len(request.Body) != 0 {
					t.Fatal(request)
				}
			case "searxng":
				if v.Get("q") != query || v.Get("time_range") != "week" {
					t.Fatal(v)
				}
			default:
				var body struct {
					Query    string
					Messages []struct{ Content string }
				}
				if err := json.Unmarshal(request.Body, &body); err != nil {
					t.Fatal(err)
				}
				if engine == "baidu" && len(body.Messages) == 1 {
					body.Query = body.Messages[0].Content
				}
				if body.Query != query {
					t.Fatal(body)
				}
			}
		})
	}
}

func TestFeedTopicReachesBuiltinDrivers(t *testing.T) {
	const subject = "quantum computing error correction"
	var visited sync.Map
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		visited.Store(r.Host, true)
		check := func(key, want string) {
			if got := r.URL.Query().Get(key); got != want {
				t.Errorf("%s query %q, want %q", r.Host, got, want)
			}
		}
		switch r.Host {
		case "hn.algolia.com":
			check("query", subject)
			fmt.Fprint(w, `{"hits":[{"title":"Quantum computing error correction","url":"https://hn.example/story"}]}`)
		case "api.github.com":
			check("q", subject)
			fmt.Fprint(w, `{"items":[{"full_name":"quantum/error-correction","html_url":"https://github.com/quantum/error-correction"}]}`)
		case "en.wikipedia.org":
			check("srsearch", subject)
			fmt.Fprint(w, `{"query":{"search":[{"title":"Quantum error correction"}]}}`)
		case "export.arxiv.org":
			check("search_query", "all:"+subject)
			fmt.Fprint(w, `<feed><entry><title>Quantum error correction</title><id>http://arxiv.org/abs/1234.5678</id></entry></feed>`)
		case "api.gdeltproject.org":
			check("query", subject+" (sourcelang:eng OR sourcelang:zho)")
			fmt.Fprint(w, `{"articles":[]}`)
		case "feeds.bbci.co.uk", "www.ithome.com", "www.chinanews.com.cn", "sspai.com", "journal.example":
			if r.URL.RawQuery != "" {
				t.Error("sent keywords to subscription")
			}
			fmt.Fprint(w, `<rss><channel><item><title>Quantum computing</title><link>https://journal.example/quantum</link></item><item><title>Original public announcement</title><link>https://journal.example/noise</link></item></channel></rss>`)
		default:
			t.Errorf("unknown source %s", r.Host)
		}
	}))
	defer srv.Close()
	service := builtinFeedSearch(t, func(ctx context.Context, in web.Request) ([]byte, error) {
		u, err := url.Parse(in.URL)
		if err != nil {
			return nil, err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+u.RequestURI(), nil)
		if err != nil {
			return nil, err
		}
		req.Host = u.Host
		res, err := srv.Client().Do(req)
		if err != nil {
			return nil, err
		}
		defer res.Body.Close()
		return io.ReadAll(res.Body)
	})
	for _, src := range service.Sources {
		if src.Def.Engine == "gdelt" && src.Def.Timeout < 15*time.Second {
			t.Error("source budget cuts off slow TLS handshake")
		}
	}
	got, err := service.Search(t.Context(), web.Query{Query: subject, LanguageCode: "en", Limit: 10, Sources: feed.ParseSubscriptions("RSS: https://journal.example/rss")})
	if err != nil || len(got.Results) != 5 {
		t.Fatal(got, err)
	}
	for _, host := range []string{"feeds.bbci.co.uk", "www.ithome.com", "www.chinanews.com.cn", "sspai.com", "journal.example", "api.gdeltproject.org", "en.wikipedia.org", "export.arxiv.org", "api.github.com", "hn.algolia.com"} {
		if _, ok := visited.Load(host); !ok {
			t.Errorf("missing source %s", host)
		}
	}
	for _, hit := range got.Results {
		if !strings.Contains(strings.ToLower(hit.Title), "quantum") || hit.URLID == "" {
			t.Fatal(hit)
		}
	}
}
