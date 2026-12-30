package settings

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	webcap "github.com/dearsprout/sprout/internal/capabilities/web"
	"github.com/dearsprout/sprout/internal/config"
	"github.com/dearsprout/sprout/internal/features/assistant"
	promptdata "github.com/dearsprout/sprout/internal/features/prompts/contract"
	webdata "github.com/dearsprout/sprout/internal/features/web/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/registry"
	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/engine/external"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	review "github.com/dearsprout/sprout/internal/security/review"
	"github.com/dearsprout/sprout/internal/shared/telemetry"
)

type searchDriver struct {
	external.Driver
	search func(context.Context, external.SearchRequest) (external.SearchResponse, error)
}

func (d searchDriver) Search(ctx context.Context, q external.SearchRequest) (external.SearchResponse, error) {
	return d.search(ctx, q)
}

type searchReview struct{ blocked atomic.Int32 }

func (p *searchReview) ReviewExternal(_ context.Context, input review.ExternalInput) (review.Review, error) {
	if input.Tool != "browser.search" || input.Source != review.WebSource {
		return review.Review{}, errors.New("wrong review path")
	}
	if strings.Contains(input.Text, "injected") {
		p.blocked.Add(1)
		return review.Review{Disposition: review.Block}, nil
	}
	return review.Review{Disposition: review.Pass}, nil
}

func searchFixture(t *testing.T) LiveSearch {
	t.Helper()
	s := builtinFeedSearch(t, nil)
	if s.Runtime == nil || s.Runtime.Timeout != 40*time.Second {
		t.Fatal("missing runtime source")
	}
	s.Sources = []webcap.Source{{Def: webcap.SourceDef{ID: "free", Engine: "rss", Verticals: []string{"news", "general"}, Weight: 1, Timeout: time.Second}, Engine: webcap.EngineFunc(func(ctx context.Context, q webcap.Query) ([]webcap.Result, error) {
		return []webcap.Result{{Title: q.Query, URL: "https://free.org/one", PublishedAt: time.Now().UTC().Format(time.DateOnly)}}, nil
	})}}

	live := new(registry.Live[assembled])
	if err := live.Update(func(*assembled) (*assembled, error) { return &assembled{search: s}, nil }); err != nil {
		t.Fatal(err)
	}
	return LiveSearch{Current: live, Judge: &searchReview{}, Slots: make(chan struct{}, SearchConcurrency), Screen: func(context.Context, string, map[string]string) error { return nil }}
}

func searchContext(ctx context.Context, d external.Driver, runtime, model string) context.Context {
	ctx = context.WithValue(ctx, ReviewDriverKey{}, map[string]external.Driver{"pinned": d, "other": d, "builtin": d})
	return agent.WithSnapshot(ctx, agent.Snapshot{Cursor: agent.Checkpoint{Runtime: runtime, Model: model}})
}

func TestSearchUsesOnlyCallingRuntime(t *testing.T) {
	s := searchFixture(t)
	var logs bytes.Buffer
	ctx := telemetry.WithLogger(t.Context(), slog.New(slog.NewJSONHandler(&logs, nil)))
	ctx = promptdata.WithLookup(ctx, func(id string) (string, bool) { return "pinned instruction", id == "browser/runtime-search" })
	var sent, calls atomic.Int32
	var usage []llm.Call
	s.Observe = func(c llm.Call) { usage = append(usage, c) }
	q := webcap.Query{Query: "private-query 雪&x", LanguageCode: "zh", Verticals: []string{"news"}, TimeSensitivity: "recent_3d", Limit: 8}
	s.Screen = func(_ context.Context, uri string, _ map[string]string) error {
		u, err := url.Parse(uri)
		if err != nil || u.Query().Get("q") != q.Query || u.Query().Get("language_code") != "zh" {
			t.Error("query missing from outbound review")
		}
		sent.Add(1)
		return nil
	}
	d := searchDriver{search: func(ctx context.Context, in external.SearchRequest) (external.SearchResponse, error) {
		if sent.Load() != calls.Add(1) || in.System != "pinned instruction" || in.Query.Query != q.Query || in.Query.Limit != 8 || in.Query.TimeSensitivity != "recent_3d" || in.Query.Language != "zh" {
			t.Error("wrong request")
		}
		return external.SearchResponse{Submitted: true, Usage: llm.Usage{InputTokens: 173}, Results: []external.SearchResult{
			{Title: in.Model, URL: "https://runtime.org/two?utm_source=x", PublishedAt: time.Now().UTC().Format(time.DateOnly)},
			{Title: "duplicate", URL: "https://free.org/one#top", PublishedAt: time.Now().UTC().Format(time.DateOnly)},
			{Title: "old", URL: "https://old.org/three", PublishedAt: time.Now().UTC().AddDate(0, 0, -30).Format(time.DateOnly)},
			{Title: "injected", URL: "https://blocked.org/four", PublishedAt: time.Now().UTC().Format(time.DateOnly)},
		}}, nil
	}}
	for _, r := range []struct {
		name, model string
		count       int32
	}{{"pinned", "m", 1}, {"pinned", "m", 1}, {"builtin", "m", 1}, {"", "m", 1}, {"missing", "m", 1}, {"pinned", "", 1}, {"pinned", "m2", 2}, {"other", "m2", 3}} {
		res, err := s.Search(searchContext(ctx, d, r.name, r.model), q)
		if err != nil || calls.Load() != r.count {
			t.Fatal(r, err, calls.Load())
		}
		if (r.name != "pinned" && r.name != "other") || r.model == "" {
			if _, ok := res.Sources["runtime"]; ok || len(res.Results) != 1 || res.Results[0].Source != "free" {
				t.Fatal("runtime leaked", res)
			}
			continue
		}
		if len(res.Results) != 2 || res.Dropped != 1 || !res.LanguageApplied || res.Sources["runtime"].Results != 4 {
			t.Fatal(res)
		}
		h := res.Results[1]
		if h.URL != "https://runtime.org/two" || h.URLID != webcap.SourceID(h.URL) || h.Title != r.model {
			t.Fatal(h)
		}
	}
	if s.Judge.(*searchReview).blocked.Load() != 4 || len(usage) != 3 || usage[0].Provider != RuntimeKey("pinned") || usage[0].Model != "m" || usage[0].Usage.InputTokens != 173 || usage[0].Category != "browser.search" || usage[0].Failed {
		t.Fatal("review or metering", usage)
	}
	if strings.Contains(logs.String(), "private-query") || strings.Contains(logs.String(), "pinned") || !strings.Contains(logs.String(), "duration_ms") {
		t.Fatal("log boundary")
	}
}

func TestRuntimeSearchCounts(t *testing.T) {
	s := searchFixture(t)
	var logs bytes.Buffer
	ctx := telemetry.WithLogger(t.Context(), slog.New(slog.NewJSONHandler(&logs, nil)))
	driver := searchDriver{search: func(_ context.Context, req external.SearchRequest) (external.SearchResponse, error) {
		out := external.SearchResponse{Submitted: true, SearchActions: 2}
		switch req.Query.Query {
		case "private-filtered":
			out.ModelResults = 2
		case "private-duplicates":
			out.ModelResults = 4
			out.Results = []external.SearchResult{{URL: "https://private.example/item"}, {URL: "https://private.example/item#top"}, {URL: "http://127.0.0.1/"}}
		}
		return out, nil
	}}
	for _, tc := range []struct {
		query                       string
		model, filtered, normalized int
		cached                      bool
	}{
		{"private-empty", 0, 0, 0, false},
		{"private-filtered", 2, 0, 0, false},
		{"private-duplicates", 4, 3, 1, false},
		{"private-duplicates", 0, 0, 1, true},
	} {
		logs.Reset()
		_, err := s.Search(searchContext(ctx, driver, "pinned", "m"), webcap.Query{Query: tc.query})
		var entry struct {
			Msg               string
			Cached, Available bool
			Model             *int `json:"model_results"`
			Filtered          *int `json:"filtered_results"`
			Actions           *int `json:"search_actions"`
			Results           int
		}
		if err != nil || json.Unmarshal(logs.Bytes(), &entry) != nil || entry.Msg != "runtime search" || !entry.Available ||
			entry.Cached != tc.cached || entry.Results != tc.normalized || strings.Contains(logs.String(), "private") {
			t.Fatal(err, logs.String())
		}
		if tc.cached {
			if entry.Model != nil || entry.Filtered != nil || entry.Actions != nil {
				t.Fatal("cached counts attributed to a new model call", logs.String())
			}
		} else if entry.Model == nil || *entry.Model != tc.model || entry.Filtered == nil || *entry.Filtered != tc.filtered ||
			entry.Actions == nil || *entry.Actions != 2 {
			t.Fatal("missing retrieval counts", logs.String())
		}
	}
}

func TestRuntimeSearchFallsBack(t *testing.T) {
	for _, tc := range []struct {
		kind string
		err  error
	}{
		{"quota", external.Quota}, {"not_logged_in", external.NotLoggedIn}, {"blocked", nil}, {"timeout", nil}, {"invalid_response", external.SearchInvalid},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			s := searchFixture(t)
			var calls atomic.Int32
			var logs bytes.Buffer
			ctx := telemetry.WithLogger(t.Context(), slog.New(slog.NewJSONHandler(&logs, nil)))
			if tc.kind == "blocked" {
				s.Screen = func(context.Context, string, map[string]string) error { return errors.New("private") }
			}
			if tc.kind == "timeout" {
				s.Current.Load().search.Runtime.Timeout = 100 * time.Millisecond
			}
			d := searchDriver{search: func(ctx context.Context, _ external.SearchRequest) (external.SearchResponse, error) {
				calls.Add(1)
				if tc.kind == "timeout" {
					<-ctx.Done()
					return external.SearchResponse{}, ctx.Err()
				}
				return external.SearchResponse{}, tc.err
			}}
			for i := range 4 {
				res, err := s.Search(searchContext(ctx, d, "pinned", "m"), webcap.Query{Query: fmt.Sprintf("topic %d", i)})
				if err != nil || len(res.Results) != 1 || res.Results[0].Source != "free" || res.Sources["runtime"].Available {
					t.Fatal(err, res)
				}
			}
			want := int32(3)
			if tc.kind == "blocked" {
				want = 0
			}
			if calls.Load() != want || !strings.Contains(logs.String(), `"error_kind":"`+tc.kind+`"`) || strings.Contains(logs.String(), "private") {
				t.Fatal(calls.Load(), logs.String())
			}
		})
	}
}

func TestRuntimeSearchConcurrency(t *testing.T) {
	s := searchFixture(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var workers sync.WaitGroup
	var active, calls atomic.Int32
	started := make(chan struct{}, 8)
	release := make(chan struct{})
	d := searchDriver{search: func(ctx context.Context, _ external.SearchRequest) (external.SearchResponse, error) {
		if active.Add(1) > 4 {
			t.Error("too many simultaneous searches")
		}
		defer active.Add(-1)
		calls.Add(1)
		started <- struct{}{}
		select {
		case <-release:
		case <-ctx.Done():
		}
		return external.SearchResponse{}, ctx.Err()
	}}
	for i := range 8 {
		workers.Go(func() {
			res, err := s.Search(searchContext(ctx, d, "pinned", fmt.Sprint(i)), webcap.Query{Query: "topic"})
			if err != nil || !res.Sources["runtime"].Available {
				t.Error(res, err)
			}
		})
	}
	for range 4 {
		select {
		case <-started:
		case <-ctx.Done():
			t.Fatal("concurrency barrier")
		}
	}
	close(release)
	workers.Wait()
	if calls.Load() != 8 || active.Load() != 0 {
		t.Fatal(calls.Load(), active.Load())
	}
}

func TestRuntimeSearchAvailabilityAndOptOut(t *testing.T) {
	s := searchFixture(t)
	c := s.Current.Load()
	c.search.Sources = nil
	c.Routes = &ModelRoutes{Config: Options{Config: config.Config{Runtimes: map[string]config.Runtime{"remote": {Type: "codex"}, "other": {Type: "qoder"}}}}}
	c.Agents = assistant.Registry{
		"feed":     {Agent: agent.Agent{Model: agent.Model{Runtime: "remote"}}},
		"chat":     {Agent: agent.Agent{Model: agent.Model{Runtime: "builtin"}}},
		"subagent": {Agent: agent.Agent{Model: agent.Model{Runtime: "other"}}},
	}
	for _, kind := range []string{"chat", "subagent", "feed"} {
		w := workdata.Work{Submission: workdata.Submission{Kind: kind}}
		if webdata.SearchAvailable(s, w) != (kind == "feed") {
			t.Fatal(kind)
		}
		w.Resume = &workdata.Resume{Cursor: agent.Checkpoint{Runtime: "remote"}}
		if !webdata.SearchAvailable(s, w) {
			t.Fatal("resume ignored")
		}
	}
	d := c.search.Runtime.Clone()
	off := false
	d.Enabled = &off
	service, err := (SearchDeps{Store: c.search.Store}).build([]webcap.SourceDef{d}, nil)
	if err != nil || service.Runtime != nil {
		t.Fatal("disabled source still bound", err)
	}
	c.search = service
	if s.AvailableForWork(workdata.Work{Submission: workdata.Submission{Kind: "feed"}}) {
		t.Fatal("disabled source exposed")
	}
}
