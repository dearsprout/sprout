package baidu

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/dearsprout/sprout/internal/capabilities/web"
)

func New(d web.SourceDef, key string, transport web.Transport) web.Engine {
	return web.EngineFunc(func(ctx context.Context, q web.Query) ([]web.Result, error) {
		body, _ := json.Marshal(map[string]any{"messages": []map[string]string{{"role": "user", "content": q.Query}}, "search_source": "baidu_search_v2", "edition": "standard", "resource_type_filter": []map[string]any{{"type": "web", "top_k": q.Limit}}})
		req := web.Request{URL: "https://qianfan.baidubce.com/v2/ai_search/web_search", Body: body, Bearer: key}
		raw, err := q.Send(ctx, transport, req)
		if err != nil {
			return nil, err
		}
		var wire struct {
			References []struct{ Title, URL, Snippet, Content, Date string }
			ErrorCode  int             `json:"error_code"`
			Failure    json.RawMessage `json:"error"`
		}
		if json.Unmarshal(raw, &wire) != nil || wire.References == nil || len(wire.Failure) > 0 && string(wire.Failure) != "null" || wire.ErrorCode != 0 {
			return nil, errors.New("invalid baidu response")
		}
		var hits []web.Result
		for _, h := range wire.References {

			if h.Snippet == "" {
				h.Snippet = h.Content
			}
			hits = append(hits, web.Result{Title: h.Title, URL: h.URL, Snippet: h.Snippet, PublishedAt: h.Date})
		}
		return hits, nil
	})
}
