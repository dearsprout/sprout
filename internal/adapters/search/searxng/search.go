package searxng

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/dearsprout/sprout/internal/capabilities/web"
	"net/url"
)

func New(d web.SourceDef, key string, transport web.Transport) web.Engine {
	return web.EngineFunc(func(ctx context.Context, q web.Query) ([]web.Result, error) {
		v := url.Values{"q": {q.Query}, "format": {"json"}, "categories": {"general"}}
		if q.LanguageCode != "" {
			v.Set("language", q.LanguageCode)
		}
		if d.Params.Engines != "" {
			v.Set("engines", d.Params.Engines)
		}
		if days := q.WindowDays(); days > 0 {
			window := "year"
			if days <= 7 {
				window = "week"
			} else if days <= 30 {
				window = "month"
			}
			v.Set("time_range", window)
		}
		req := web.Request{URL: d.Params.URL + "?" + v.Encode(), Bearer: key}
		raw, err := q.Send(ctx, transport, req)
		if err != nil {
			return nil, err
		}
		var wire struct {
			Results []struct{ Title, URL, Content, PublishedDate string }
			Failure json.RawMessage `json:"error"`
		}
		if json.Unmarshal(raw, &wire) != nil || wire.Results == nil || len(wire.Failure) > 0 && string(wire.Failure) != "null" {
			return nil, errors.New("invalid searxng response")
		}
		var hits []web.Result
		for _, h := range wire.Results {
			hits = append(hits, web.Result{Title: h.Title, URL: h.URL, Snippet: h.Content, PublishedAt: h.PublishedDate})
		}
		return hits, nil
	})
}
