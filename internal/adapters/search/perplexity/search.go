package perplexity

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/dearsprout/sprout/internal/capabilities/web"
)

func New(d web.SourceDef, key string, transport web.Transport) web.Engine {
	return web.EngineFunc(func(ctx context.Context, q web.Query) ([]web.Result, error) {
		params := map[string]any{"query": q.Query, "max_results": q.Limit, "max_tokens_per_page": 1024}
		if days := q.WindowDays(); days > 0 {
			params["search_after_date_filter"] = time.Now().UTC().AddDate(0, 0, -days).Format("01/02/2006")
		}
		body, _ := json.Marshal(params)
		req := web.Request{URL: "https://api.perplexity.ai/search", Body: body, Bearer: key}
		raw, err := q.Send(ctx, transport, req)
		if err != nil {
			return nil, err
		}
		var wire struct {
			Results []struct{ Title, URL, Snippet, Date string }
			Failure json.RawMessage `json:"error"`
		}
		if json.Unmarshal(raw, &wire) != nil || wire.Results == nil || len(wire.Failure) > 0 && string(wire.Failure) != "null" {
			return nil, errors.New("invalid perplexity response")
		}
		var hits []web.Result
		for _, h := range wire.Results {
			hits = append(hits, web.Result{Title: h.Title, URL: h.URL, Snippet: h.Snippet, PublishedAt: h.Date})
		}
		return hits, nil
	})
}
