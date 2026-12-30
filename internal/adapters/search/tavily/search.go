package tavily

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/dearsprout/sprout/internal/capabilities/web"
)

func New(d web.SourceDef, key string, transport web.Transport) web.Engine {
	return web.EngineFunc(func(ctx context.Context, q web.Query) ([]web.Result, error) {
		params := map[string]any{"query": q.Query, "topic": "general", "max_results": q.Limit, "search_depth": "basic", "include_answer": false}
		if q.PreferNews || q.NewsVertical() || d.Params.Topic == "news" {
			window := d.Params.NewsTimeRange
			if window == "" {
				window = "week"
			}
			params["topic"], params["time_range"] = "news", window
			params["include_published_date"] = true
		}
		if days := q.WindowDays(); days > 0 {
			delete(params, "time_range")
			params["start_date"] = time.Now().UTC().AddDate(0, 0, -days).Format(time.DateOnly)
			params["include_published_date"] = true
		}
		body, _ := json.Marshal(params)
		req := web.Request{URL: "https://api.tavily.com/search", Body: body, Bearer: key}
		raw, err := q.Send(ctx, transport, req)
		if err != nil {
			return nil, err
		}
		var wire struct {
			Results []struct {
				Title, URL, Content string
				PublishedDate       string `json:"published_date"`
			}
			Failure json.RawMessage `json:"error"`
		}
		if json.Unmarshal(raw, &wire) != nil || wire.Results == nil || len(wire.Failure) > 0 && string(wire.Failure) != "null" {
			return nil, errors.New("invalid tavily response")
		}
		var hits []web.Result
		for _, h := range wire.Results {
			hits = append(hits, web.Result{Title: h.Title, URL: h.URL, Snippet: h.Content, PublishedAt: h.PublishedDate})
		}
		return hits, nil
	})
}
