package assistant

// Historical research fixtures use Responses-shaped search recordings. This
// test-only reader adapts those recordings; production has no hosted-search path.
import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	inference "github.com/dearsprout/sprout/internal/adapters/model"
	webcap "github.com/dearsprout/sprout/internal/capabilities/web"
	"net/http"
	"strings"
	"time"
)

func fixtureSearch(config inference.Config) webcap.Searcher {
	if config.Endpoint != "https://api.openai.com/v1/responses" {
		return nil
	}
	return webcap.SearchFunc(func(ctx context.Context, q webcap.Query) (webcap.Response, error) {
		raw, _ := json.Marshal(map[string]any{"model": config.Model, "input": q.Query, "tools": []map[string]string{{"type": "browser.search"}}})
		req, err := http.NewRequestWithContext(ctx, "POST", config.Endpoint, bytes.NewReader(raw))
		if err != nil {
			return webcap.Response{}, err
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			return webcap.Response{}, err
		}
		defer res.Body.Close()
		var wire struct{ Output []json.RawMessage }
		if err = json.NewDecoder(res.Body).Decode(&wire); err != nil {
			return webcap.Response{}, err
		}
		if res.StatusCode != 200 {
			return webcap.Response{}, errors.New("fixture search failed")
		}
		return fixtureSearchResult(q.Query, wire.Output), nil
	})
}
func fixtureSearchResult(query string, items []json.RawMessage) webcap.Response {
	out := webcap.Response{Provider: "fixture", Query: query, RetrievedAt: time.Now(), Results: []webcap.Result{}}
	for _, raw := range items {
		var item struct {
			Type, Status string
			Action       struct{ Sources []struct{ URL string } }
		}
		_ = json.Unmarshal(raw, &item)
		if item.Type != "web_search_call" || item.Status != "completed" {
			continue
		}
		for _, s := range item.Action.Sources {
			if strings.TrimSpace(s.URL) != "" {
				out.Results = append(out.Results, webcap.Result{URL: s.URL})
			}
		}
	}
	return out
}
