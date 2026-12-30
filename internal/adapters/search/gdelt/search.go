package gdelt

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/dearsprout/sprout/internal/capabilities/web"
	"net/url"
	"strconv"
	"strings"
)

func New(d web.SourceDef, key string, transport web.Transport) web.Engine {
	return web.EngineFunc(func(ctx context.Context, q web.Query) ([]web.Result, error) {
		query := q.Query
		if len(d.Params.SourceLang) > 0 {
			query += " (sourcelang:" + strings.Join(d.Params.SourceLang, " OR sourcelang:") + ")"
		}
		params := url.Values{"query": {query}, "format": {"json"}, "mode": {"artlist"}, "maxrecords": {strconv.Itoa(q.Limit)}}
		if d.Params.Timespan != "" {
			params.Set("timespan", d.Params.Timespan)
		}
		if days := q.WindowDays(); days > 0 {
			params.Set("timespan", strconv.Itoa(min(days, 90))+"d")
		}
		req := web.Request{URL: "https://api.gdeltproject.org/api/v2/doc/doc?" + params.Encode()}
		raw, err := q.Send(ctx, transport, req)
		if err != nil {
			return nil, err
		}
		var wire struct {
			Articles []struct{ Title, URL, SeenDate string }
			Failure  json.RawMessage `json:"error"`
		}
		if json.Unmarshal(raw, &wire) != nil || wire.Articles == nil || len(wire.Failure) > 0 && string(wire.Failure) != "null" {
			return nil, errors.New("invalid gdelt response")
		}
		var hits []web.Result
		for _, h := range wire.Articles {
			hits = append(hits, web.Result{Title: h.Title, URL: h.URL, IndexedAt: h.SeenDate})
		}
		return hits, nil
	})
}
