package tools

import (
	"context"
	"encoding/json"
	"time"

	webcap "github.com/dearsprout/sprout/internal/capabilities/web"
	assistantdata "github.com/dearsprout/sprout/internal/features/roles/contract"
	tooldata "github.com/dearsprout/sprout/internal/features/tool/contract"
	webdata "github.com/dearsprout/sprout/internal/features/web/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
)

var publicOpenFields = []rttool.Field{rttool.Required("url_id"), {Name: "outlink_idx", Kind: "integer"}, {Name: "line_start", Kind: "integer"}, {Name: "max_age_minutes", Kind: "integer"}}

func (r *Tools) searchPublic(ctx context.Context, _ assistantdata.Invocation, a rttool.Arguments) (any, error) {
	q, err := rttool.DecodeArguments(string(a["primary_query"]), 4096)
	if err != nil {
		return nil, err
	}
	q, err = rttool.ValidateArguments([]rttool.Field{rttool.Required("query"), rttool.Required("language_code"), rttool.Optional("since"), rttool.Optional("until")}, q)
	if err != nil {
		return nil, err
	}
	request := webcap.Query{Query: q.Text("query"), LanguageCode: q.Text("language_code"), TimeSensitivity: a.Text("time_sensitivity")}
	if a.Has("verticals") && json.Unmarshal(a["verticals"], &request.Verticals) != nil {
		return nil, rttool.InputError("invalid verticals")
	}
	for key, field := range map[string]*time.Time{"since": &request.Since, "until": &request.Until} {
		if q.Has(key) {
			*field, err = time.Parse(time.RFC3339, q.Text(key))
			if err != nil {
				return nil, rttool.InputError("expected RFC3339 time")
			}
		}
	}
	if err = request.Validate(); err != nil {
		return nil, rttool.InputError(err.Error())
	}
	result, err := r.Search.Search(ctx, request)
	if err != nil {
		return nil, err
	}
	for i, h := range result.Results {
		result.Results[i].URLID = webcap.SourceID(h.URL)
	}
	return result, nil
}

func (r *Tools) read(ctx context.Context, w assistantdata.Invocation, a rttool.Arguments, op string) (any, error) {
	o, err := observations(ctx, w.Work)
	if err != nil {
		return nil, err
	}
	store, _ := r.Store.(webcap.Snapshots)
	pages := webcap.Pages{Observations: o, Reader: r.PublicReader, Store: store, Scope: w.SessionID}
	id := a.Text("url_id")
	switch op {
	case "browser.find":
		hits, err := pages.Find(ctx, id, a.Text("pattern"))
		if err != nil {
			return nil, rttool.InputError(err.Error())
		}
		return map[string]any{"url_id": id, "matches": hits}, nil
	case "browser.lookup_citation_url":
		address, err := o.Citation(id)
		if err != nil {
			return nil, rttool.InputError(err.Error())
		}
		return map[string]string{"url_id": id, "url": address}, nil
	default:
		var age *int
		if a.Has("max_age_minutes") {
			n := int(a.Integer("max_age_minutes"))
			age = &n
		}
		outlink := int(a.Integer("outlink_idx"))
		if a.Has("outlink_idx") && outlink < 1 {
			return nil, rttool.InputError("invalid outlink_idx")
		}
		view, err := pages.Open(ctx, id, outlink, int(a.Integer("line_start")), age)
		if err == webcap.ErrSource || err == webcap.ErrWindow || err == webcap.ErrMaxAge || err == webcap.ErrSnapshot {
			return nil, rttool.InputError(err.Error())
		}
		return view, err
	}
}

func (r *Tools) RegisterSearch() {
	if r.Search != nil {
		r.Add("browser.search", "tools/browser-search", tooldata.Use(tooldata.Serial, tooldata.AppResearch, tooldata.Deferred, tooldata.Standard, tooldata.Show(tooldata.WebSearch, "搜索", "正在搜索网页", "searching_web")), webSearchFields, r.searchPublic)
		e := r.Entries.Get("browser.search")
		// Leave time for fusion and injection review after hosted search.
		e.ExternalTimeout = time.Minute
		e.Receipt = tooldata.BrowserSummary
		e.Allowed = func(w workdata.Work) bool { return webdata.SearchAvailable(r.Search, w) }
		r.Entries.Set("browser.search", e)
	}
	if r.PublicReader == nil {
		return
	}
	for _, op := range []struct {
		name, prompt string
		policy       tooldata.Policy
		fields       []rttool.Field
	}{
		{"browser.open", "tools/browser-open", tooldata.Use(tooldata.Serial, tooldata.AppResearch, tooldata.Deferred, tooldata.Standard, tooldata.Show(tooldata.Open, "打开", "正在打开网页", "searching_web")), publicOpenFields},
		{"browser.find", "tools/browser-find", tooldata.Use(tooldata.Serial, tooldata.Research, tooldata.Deferred, tooldata.Standard, tooldata.Show(tooldata.Find, "查找", tooldata.Generic, "searching_web")), []rttool.Field{rttool.Required("url_id"), rttool.Required("pattern")}},
		{"browser.lookup_citation_url", "tools/browser-lookup-citation-url", tooldata.Use(tooldata.Serial, tooldata.Research, tooldata.Deferred, tooldata.Standard, tooldata.Show(tooldata.Plain, "核对引用网址", tooldata.Generic, "searching_web")), []rttool.Field{rttool.Required("url_id")}},
	} {
		r.Add(op.name, op.prompt, op.policy.WithReceipt(tooldata.BrowserSummary), op.fields, func(ctx context.Context, w assistantdata.Invocation, a rttool.Arguments) (any, error) {
			return r.read(ctx, w, a, op.name)
		})
	}
}
