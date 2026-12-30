package web

import (
	"context"
	"slices"
)

type FallbackReceipt struct {
	Source      string `json:"source"`
	From        string `json:"from"`
	To          string `json:"to"`
	NewsResults int    `json:"newsResults"`
	Status      string `json:"status"`
	QuotaUsed   int    `json:"quotaUsed"`
}

// Only a preference permits broadening. A news-only source, an explicit
// vertical or a failed first request never causes a second paid request.
func (s *Service) searchSource(ctx context.Context, src Source, q Query) ([]Result, bool, *FallbackReceipt) {
	hits, ok := s.run(ctx, src, q, nil)
	d := src.Def
	if !ok || d.Engine != "tavily" || !q.PreferNews || len(q.Verticals) > 0 || d.Params.Topic == "news" || !slices.Contains(d.Verticals, "general") {
		return hits, ok, nil
	}
	minimum := 3
	if n := d.Params.NewsMinResults; n != nil {
		minimum = *n
	}
	if len(hits) >= min(q.Limit, minimum) {
		return hits, true, nil
	}
	receipt := &FallbackReceipt{Source: d.ID, From: "news", To: "general", NewsResults: len(hits), Status: "skipped"}
	q.PreferNews, q.Verticals = false, []string{"general"}
	extra, success := s.run(ctx, src, q, receipt)
	if success {
		// Keep news first and prevent duplicate URLs from scoring twice.
		hits = normalize(append(slices.Clone(hits), extra...), d, q)
	}
	return hits, true, receipt
}
