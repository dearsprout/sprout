package hn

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
		v := url.Values{"query": {q.Query}, "tags": {"story"}, "hitsPerPage": {strconv.Itoa(q.Limit)}}
		if days := q.WindowDays(); days > 0 {
			start := time.Now().UTC().AddDate(0, 0, -days)
			v.Set("numericFilters", "created_at_i>="+strconv.FormatInt(start.Unix(), 10))
		}
		req := web.Request{URL: "https://hn.algolia.com/api/v1/search?" + v.Encode()}
		raw, err := q.Send(ctx, transport, req)
		if err != nil {
			return nil, err
		}
		var wire struct {
			Hits []struct {
				Title, URL, ObjectID string
				Created              string `json:"created_at"`
				Text                 string `json:"story_text"`
			}
			Failure json.RawMessage `json:"error"`
		}
		if json.Unmarshal(raw, &wire) != nil || wire.Hits == nil || len(wire.Failure) > 0 && string(wire.Failure) != "null" {
			return nil, errors.New("invalid hn response")
		}
		var hits []web.Result
		for _, h := range wire.Hits {
			if h.URL == "" && h.ObjectID != "" {
				h.URL = "https://news.ycombinator.com/item?id=" + url.QueryEscape(h.ObjectID)
			}
			hits = append(hits, web.Result{Title: h.Title, URL: h.URL, Snippet: h.Text, PublishedAt: h.Created})
		}
		return hits, nil
	})
}
