package arxiv

import (
	"context"
	"encoding/xml"
	"github.com/dearsprout/sprout/internal/capabilities/web"
	"net/url"
	"strconv"
	"strings"
	"time"
)

func New(_ web.SourceDef, _ string, transport web.Transport) web.Engine {
	return web.EngineFunc(func(ctx context.Context, q web.Query) ([]web.Result, error) {
		v := url.Values{"search_query": {"all:" + q.Query}, "max_results": {strconv.Itoa(q.Limit)}}
		if days := q.WindowDays(); days > 0 {
			start := time.Now().UTC().AddDate(0, 0, -days)
			v.Set("search_query", "("+v.Get("search_query")+") AND submittedDate:["+start.Format("200601021504")+" TO "+time.Now().UTC().Format("200601021504")+"]")
		}
		raw, err := q.Send(ctx, transport, web.Request{URL: "https://export.arxiv.org/api/query?" + v.Encode()})
		if err != nil {
			return nil, err
		}
		var data struct {
			XMLName xml.Name `xml:"feed"`
			Entries []struct {
				Title     string `xml:"title"`
				ID        string `xml:"id"`
				Summary   string `xml:"summary"`
				Published string `xml:"published"`
			} `xml:"entry"`
		}
		if err = xml.Unmarshal(raw, &data); err != nil {
			return nil, err
		}
		var hits []web.Result
		for _, e := range data.Entries {
			hits = append(hits, web.Result{Title: e.Title, URL: strings.Replace(e.ID, "http://arxiv.org/", "https://arxiv.org/", 1), Snippet: e.Summary, PublishedAt: e.Published})
		}
		return hits, nil
	})
}
