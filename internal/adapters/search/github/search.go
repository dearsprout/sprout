package github

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/dearsprout/sprout/internal/capabilities/web"
	"net/url"
	"strconv"
	"time"
)

func New(d web.SourceDef, key string, transport web.Transport) web.Engine {
	return web.EngineFunc(func(ctx context.Context, q web.Query) ([]web.Result, error) {
		v := url.Values{"q": {q.Query}, "per_page": {strconv.Itoa(q.Limit)}}
		if days := q.WindowDays(); days > 0 {
			start := time.Now().UTC().AddDate(0, 0, -days)
			v.Set("q", q.Query+" pushed:>="+start.Format(time.DateOnly))
		}
		req := web.Request{URL: "https://api.github.com/search/repositories?" + v.Encode(), Bearer: key}
		raw, err := q.Send(ctx, transport, req)
		if err != nil {
			return nil, err
		}
		var wire struct {
			Items []struct {
				FullName    string `json:"full_name"`
				URL         string `json:"html_url"`
				Description string
				Created     string `json:"created_at"`
			}
			Failure json.RawMessage `json:"error"`
		}
		if json.Unmarshal(raw, &wire) != nil || wire.Items == nil || len(wire.Failure) > 0 && string(wire.Failure) != "null" {
			return nil, errors.New("invalid github response")
		}
		var hits []web.Result
		for _, h := range wire.Items {
			hits = append(hits, web.Result{Title: h.FullName, URL: h.URL, Snippet: h.Description, PublishedAt: h.Created})
		}
		return hits, nil
	})
}
