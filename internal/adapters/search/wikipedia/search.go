package wikipedia

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/dearsprout/sprout/internal/capabilities/web"
	"html"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

func New(d web.SourceDef, key string, transport web.Transport) web.Engine {
	return web.EngineFunc(func(ctx context.Context, q web.Query) ([]web.Result, error) {
		lang := d.Params.Language
		if lang == "" {
			lang, _, _ = strings.Cut(strings.ToLower(q.LanguageCode), "-")
			if !regexp.MustCompile("^[a-z]{2,12}$").MatchString(lang) {
				lang = "en"
			}
		}
		base := "https://" + lang + ".wikipedia.org"
		v := url.Values{"action": {"query"}, "list": {"search"}, "srsearch": {q.Query}, "srlimit": {strconv.Itoa(q.Limit)}, "format": {"json"}}
		req := web.Request{URL: base + "/w/api.php?" + v.Encode()}
		raw, err := q.Send(ctx, transport, req)
		if err != nil {
			return nil, err
		}
		var wire struct {
			Query struct {
				Search []struct {
					Title, Snippet string
					PageID         int64
				}
			}
			Failure json.RawMessage `json:"error"`
		}
		if json.Unmarshal(raw, &wire) != nil || wire.Query.Search == nil || len(wire.Failure) > 0 && string(wire.Failure) != "null" {
			return nil, errors.New("invalid wikipedia response")
		}
		var hits []web.Result
		for _, h := range wire.Query.Search {
			hits = append(hits, web.Result{Title: h.Title, URL: base + "/wiki/" + url.PathEscape(strings.ReplaceAll(h.Title, " ", "_")), Snippet: html.UnescapeString(regexp.MustCompile("<[^>]*>").ReplaceAllString(h.Snippet, ""))})
		}
		return hits, nil
	})
}
