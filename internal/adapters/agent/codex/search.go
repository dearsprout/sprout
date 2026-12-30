package codex

import (
	"context"
	"encoding/json"
	"net/url"
	"strings"

	"github.com/dearsprout/sprout/internal/runtime/engine/external"
)

var _ external.SearchDriver = Driver{}

func searchSchema(limit int) object {
	fields := []string{"title", "url", "published_at", "snippet"}
	properties := object{}
	for _, name := range fields {
		properties[name] = object{"type": "string"}
	}
	item := object{"type": "object", "properties": properties, "required": fields, "additionalProperties": false}
	results := object{"type": "array", "items": item, "maxItems": limit}
	return object{"type": "object", "properties": object{"results": results}, "required": []string{"results"}, "additionalProperties": false}
}

func (d Driver) Search(ctx context.Context, in external.SearchRequest) (out external.SearchResponse, err error) {
	q := in.Query
	if in.Model == "" || strings.TrimSpace(in.System) == "" || strings.TrimSpace(q.Query) == "" || q.Limit < 1 || q.Limit > 10 {
		return out, external.Other
	}
	defer func() {
		if ctx.Err() != nil {
			out.Results, err = nil, ctx.Err()
		}
	}()
	d, cleanup, err := d.temporary("search")
	if err != nil {
		return out, err
	}
	defer cleanup()
	p, err := d.launch(ctx, "", in.Model, searchTool)
	if err != nil {
		return out, err
	}
	defer p.Close()
	defer p.Kill()
	// isolatedDynamicTools suppresses hosted tools too. Use the restricted
	// catalog, empty environments, and a private thread without MCP.
	t, err := p.open(ctx, external.ThreadSpec{Model: in.Model, Ephemeral: true, System: in.System})
	if err != nil {
		return out, err
	}
	body, err := json.Marshal(q)
	if err != nil {
		return out, external.Other
	}
	params := t.turnParams([]object{{"type": "text", "text": string(body)}})
	params["outputSchema"], params["effort"] = searchSchema(q.Limit), "low"
	var r struct{ Turn struct{ ID string } }
	if err = p.call(ctx, "turn/start", params, &r); err != nil {
		return out, err
	}
	if r.Turn.ID == "" {
		return out, external.Other
	}
	out.Submitted = true
	err = t.waitSearch(ctx, r.Turn.ID, q.Limit, &out)
	return out, err
}

type searchItem struct {
	Type, Text, Phase string
	Action            struct{ Type string }
	Results           []struct{ URL string }
}

func (t *thread) waitSearch(ctx context.Context, turn string, limit int, out *external.SearchResponse) error {
	var text string
	var urls map[string]bool
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-t.Done:
			return external.Interrupted
		case f := <-t.incoming:
			switch f.Method {
			case "item/completed":
				var v struct {
					ThreadID, TurnID string
					Item             searchItem
				}
				if json.Unmarshal(f.Params, &v) != nil || v.ThreadID != t.id || v.TurnID != turn {
					return external.SearchInvalid
				}
				item := v.Item
				switch item.Type {
				case "webSearch":
					// Only search.results enumerates hits. In 0.180.0 hosted
					// searches normally omit it. Query terms and open/find
					// targets neither define nor extend a result list.
					if item.Action.Type != "search" {
						continue
					}
					out.SearchActions++
					if item.Results != nil && urls == nil {
						urls = make(map[string]bool)
					}
					for _, result := range item.Results {
						if result.URL != "" {
							urls[result.URL] = true
						}
					}
				case "agentMessage":
					if item.Phase != "commentary" {
						if text != "" || len(item.Text) > 64<<10 {
							return external.SearchInvalid
						}
						text = item.Text
					}
				}
			case "thread/tokenUsage/updated", "error", "turn/completed", "account/rateLimits/updated":
				e := t.translate(f, turn, nil)
				switch e.Kind {
				case external.Usage:
					out.Usage.Add(e.Usage)
				case external.TurnFailed:
					if e.Failure == external.Quota {
						return quotaFailure(e.ResetsAt)
					}
					return e.Failure
				case external.TurnDone:
					var reply struct{ Results []external.SearchResult }
					if json.Unmarshal([]byte(text), &reply) != nil || reply.Results == nil {
						return external.SearchInvalid
					}
					out.ModelResults = len(reply.Results)
					if out.SearchActions == 0 {
						return external.SearchInvalid
					}
					for _, hit := range reply.Results {
						if urls != nil && !urls[hit.URL] {
							continue
						}
						u, err := url.Parse(hit.URL)
						if err != nil || u.Hostname() == "" || u.User != nil || u.Scheme != "https" && u.Scheme != "http" || strings.TrimSpace(hit.Title) == "" {
							continue
						}
						out.Results = append(out.Results, hit)
						if len(out.Results) == limit {
							break
						}
					}
					return nil
				}
			}
		}
	}
}
