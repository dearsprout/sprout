package editorial

import (
	"context"
	"encoding/json"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"

	webcap "github.com/dearsprout/sprout/internal/capabilities/web"
	"github.com/dearsprout/sprout/internal/features/feed"
	feeddata "github.com/dearsprout/sprout/internal/features/feed/contract"
	agent "github.com/dearsprout/sprout/internal/features/feed/production"
	promptdata "github.com/dearsprout/sprout/internal/features/prompts/contract"
	webdata "github.com/dearsprout/sprout/internal/features/web/contract"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/runtime/tool"
	"github.com/dearsprout/sprout/internal/shared/publicweb"
	"github.com/dearsprout/sprout/internal/shared/telemetry"
)

type material struct {
	URLs   []string `json:"urls,omitempty"`
	Opened []string `json:"opened,omitempty"`
	Images []string `json:"images,omitempty"`
}
type searchReceipt struct {
	Band      string                         `json:"time_sensitivity"`
	Verticals []string                       `json:"verticals,omitempty"`
	Count     int                            `json:"count"`
	Dropped   int                            `json:"dropped"`
	Sources   map[string]webcap.SourceCounts `json:"sources,omitempty"`
	Error     string                         `json:"error,omitempty"`
}
type searchHit struct {
	webcap.Result
	PreviouslyPublished bool `json:"previously_published,omitempty"`
}

func logSearch(ctx context.Context, q webcap.Query, res webcap.Response, err error) {
	domains := make(map[string]bool)
	for _, h := range res.Results {
		if domain := h.RegistrableDomain(); domain != "" {
			domains[domain] = true
		}
	}
	sources := make([]slog.Attr, 0, len(res.Sources))
	for _, id := range slices.Sorted(maps.Keys(res.Sources)) {
		c := res.Sources[id]
		sources = append(sources, slog.Group(id, "available", c.Available, "results", c.Results, "selected", c.Selected))
	}
	telemetry.Logger(ctx).InfoContext(ctx, "feed search", "query_chars", utf8.RuneCountInString(q.Query),
		"time_sensitivity", q.TimeSensitivity, "ok", err == nil, "distinct_domains", len(domains),
		slog.GroupAttrs("sources", sources...))
}

type readingState struct {
	Material material        `json:"material"`
	Pages    []webcap.View   `json:"pages,omitempty"`
	Searches []searchReceipt `json:"searches,omitempty"`
	Failures []string        `json:"failures,omitempty"`
}
type reading struct {
	mu        sync.Mutex
	records   *Records
	key       string
	subs      feed.Subscriptions
	published map[string]bool
	state     readingState
}

func addURL(list *[]string, urls ...string) {
	for _, u := range urls {
		if publicweb.AllowedURL(u) && !slices.Contains(*list, u) {
			*list = append(*list, u)
		}
	}
}
func newReading(ctx context.Context, id string, plan feeddata.Plan) (*reading, error) {
	b := &reading{records: WorkRecords(ctx), key: "reading/" + id, subs: feed.ParseSubscriptions(plan.Prompt)}
	// Rebuild from the frozen plan on resume. A previous citation does not
	// grant permission to open the URL in this run.
	b.published = make(map[string]bool)
	for _, c := range plan.Coverage {
		b.published[primaryURL(c)] = true
		for _, src := range c.Sources {
			b.published[webcap.Canonical(src.URL)] = true
		}
	}
	delete(b.published, "")
	raw, err := b.records.Load(ctx, b.key)
	if err != nil {
		return nil, err
	}
	if len(raw) > 0 {
		return b, json.Unmarshal(raw, &b.state)
	}
	for _, d := range b.subs {
		addURL(&b.state.Material.URLs, d.Params.URL)
	}
	if plan.Trigger == feeddata.TriggerManual {
		addURL(&b.state.Material.URLs, plan.SourceURL)
		addURL(&b.state.Material.URLs, webdata.SourceURLs(plan.Instruction)...)
	}
	return b, nil
}
func (b *reading) save(ctx context.Context) error {
	return b.records.Save(ctx, b.key, json.RawMessage(FeedEncode(b.state)))
}
func (b *reading) SavePublicPage(ctx context.Context, scope string, p publicweb.Page) (string, error) {
	raw := json.RawMessage(FeedEncode(p))
	id := publicweb.Digest(raw)
	return id, b.records.Save(ctx, scope+"/"+id, raw)
}
func (b *reading) ReadPublicPage(ctx context.Context, scope, id string) (publicweb.Page, error) {
	var p publicweb.Page
	raw, err := b.records.Load(ctx, scope+"/"+id)
	if err != nil {
		return p, err
	}
	if publicweb.Digest(raw) != id {
		return p, webcap.ErrSnapshot
	}
	return p, json.Unmarshal(raw, &p)
}
func (b *reading) tools(ctx context.Context, r *Service) []agent.Tool {
	var tools []agent.Tool
	if r.Search != nil && (r.feedSearchAvailable() || len(b.subs) > 0) {
		str := map[string]any{"type": "string"}
		params := feedObject(map[string]any{
			"primary_query":    feedObject(map[string]any{"query": str, "language_code": str}, "query", "language_code"),
			"time_sensitivity": map[string]any{"type": "string", "enum": []string{"recent_3d", "recent_14d", "recent_90d", "recent_180d"}},
			"verticals":        map[string]any{"type": "array", "items": str}}, "primary_query", "time_sensitivity")
		tools = append(tools, agent.Tool{Schema: llm.Tool{Name: "browser.search", Description: promptdata.Resolve(ctx, "feed/research-search-tool"), Parameters: llm.Schema(params)}, ReplaySafe: true, ReadOnly: true, Run: func(ctx context.Context, c tool.Call) (string, error) {
			var args struct {
				Primary struct {
					Query    string `json:"query"`
					Language string `json:"language_code"`
				} `json:"primary_query"`
				Band      string   `json:"time_sensitivity"`
				Verticals []string `json:"verticals"`
			}
			if FeedDecode(c.Arguments, &args) != nil || webcap.SensitivityDays(args.Band) == 0 || args.Primary.Language == "" {
				return `{"error":"invalid_search","required":["primary_query","time_sensitivity"]}`, nil
			}
			q := webcap.Query{Query: strings.TrimSpace(args.Primary.Query), LanguageCode: args.Primary.Language, Limit: 8, Verticals: args.Verticals, TimeSensitivity: args.Band, Sources: b.subs}
			if q.Validate() != nil {
				return `{"error":"invalid_query"}`, nil
			}
			res, err := r.Search.Search(ctx, q)
			logSearch(ctx, q, res, err)
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			b.mu.Lock()
			defer b.mu.Unlock()
			receipt := searchReceipt{args.Band, args.Verticals, len(res.Results), res.Dropped, res.Sources, ""}
			if err != nil {
				receipt.Error = "search_error"
			}
			b.state.Searches = append(b.state.Searches, receipt)
			if err != nil {
				return `{"error":"search_error"}`, b.save(ctx)
			}
			hits := make([]searchHit, len(res.Results))
			for i, h := range res.Results {
				addURL(&b.state.Material.URLs, h.URL)
				h.URLID = webcap.SourceID(h.URL)
				hits[i] = searchHit{Result: h, PreviouslyPublished: b.published[webcap.Canonical(h.URL)]}
			}
			return FeedEncode(struct {
				webcap.Response
				Results []searchHit `json:"results"`
			}{res, hits}), b.save(ctx)
		}})
	}
	if r.PublicReader == nil {
		return tools
	}
	for _, op := range []struct {
		name, prompt string
		fields       []tool.Field
	}{
		{"browser.open", "feed/open", []tool.Field{tool.Required("url_id"), {Name: "outlink_idx", Kind: "integer"}, {Name: "line_start", Kind: "integer"}, {Name: "max_age_minutes", Kind: "integer"}}},
		{"browser.find", "tools/browser-find", []tool.Field{tool.Required("url_id"), tool.Required("pattern")}},
		{"browser.lookup_citation_url", "tools/browser-lookup-citation-url", []tool.Field{tool.Required("url_id")}},
	} {
		spec := tool.Specification(op.name, op.fields)
		spec.Description = promptdata.Resolve(ctx, op.prompt)
		tools = append(tools, agent.Tool{Schema: spec, ReplaySafe: true, ReadOnly: true, Run: func(ctx context.Context, c tool.Call) (string, error) {
			a, err := tool.ParseArguments(op.fields, c.Arguments)
			if err != nil {
				return `{"error":"invalid_arguments"}`, nil
			}
			b.mu.Lock()
			p := webcap.Pages{
				Observations: webcap.Observations{URLs: slices.Clone(b.state.Material.URLs), Opened: slices.Clone(b.state.Pages)},
				Reader:       r.PublicReader, Store: b, Scope: b.key,
			}
			b.mu.Unlock()
			id := a.Text("url_id")
			switch op.name {
			case "browser.lookup_citation_url":
				u, e := p.Citation(id)
				if e != nil {
					return `{"error":"url_not_observed"}`, nil
				}
				b.mu.Lock()
				defer b.mu.Unlock()
				addURL(&b.state.Material.URLs, u)
				return FeedEncode(map[string]string{"url": u, "url_id": id}), b.save(ctx)
			case "browser.find":
				lines, e := p.Find(ctx, id, a.Text("pattern"))
				if e != nil {
					return `{"error":"invalid_snapshot_or_pattern"}`, nil
				}
				return FeedEncode(map[string]any{"matches": lines, "url_id": id}), nil
			}
			var age *int
			if a.Has("max_age_minutes") {
				v := int(a.Integer("max_age_minutes"))
				age = &v
			}
			link := int(a.Integer("outlink_idx"))
			if a.Has("outlink_idx") && link < 1 {
				return `{"error":"invalid_outlink"}`, nil
			}
			var failure string
			p.Reader = func(ctx context.Context, u string) (publicweb.Page, error) {
				doc, e := r.PublicReader(ctx, u)
				if e != nil || doc.Status != "success" {
					failure = readFailure(doc, e)
				}
				return doc, e
			}
			v, e := p.Open(ctx, id, link, int(a.Integer("line_start")), age)
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			b.mu.Lock()
			defer b.mu.Unlock()
			if failure != "" {
				b.state.Failures = append(b.state.Failures, failure)
				return FeedEncode(map[string]string{"error": failure}), b.save(ctx)
			}
			switch e {
			case webcap.ErrSource:
				if link != 0 {
					return `{"error":"invalid_outlink"}`, nil
				}
				return `{"error":"invalid_url_id"}`, nil
			case webcap.ErrWindow:
				return `{"error":"invalid_line_start"}`, nil
			case webcap.ErrMaxAge:
				return `{"error":"invalid_max_age_minutes"}`, nil
			case webcap.ErrSnapshot:
				return `{"error":"snapshot_unavailable"}`, nil
			case nil:
			default:
				return "", e
			}
			m := &b.state.Material
			addURL(&m.URLs, v.URL, v.FinalURL)
			addURL(&m.Opened, v.FinalURL)
			addURL(&m.Images, v.Cover)
			addURL(&m.Images, v.ExtraImages...)
			for _, l := range v.Links {
				addURL(&m.URLs, l.URL)
			}
			out := FeedEncode(v)
			v.Paragraphs = nil
			b.state.Pages = append(b.state.Pages, v)
			return out, b.save(ctx)
		}})
	}
	return tools
}

func (b *reading) conclude(s *FeedStory, empty string) {
	s.Material = b.state.Material
	s.Warnings = append(s.Warnings, b.state.Failures...)
	succeeded := false
	for _, q := range b.state.Searches {
		if q.Error != "" {
			s.Warnings = append(s.Warnings, q.Error)
		} else {
			succeeded = true
		}
	}
	if empty == "" {
		return
	}
	switch {
	case len(s.Material.Opened) == 0 && len(b.state.Failures) > 0:
		s.Reason = "sources_unreadable"
	case !succeeded && len(b.state.Searches) > 0 && len(s.Material.Opened) == 0:
		s.Reason = "search_error"
	default:
		s.Reason = empty
	}
}
