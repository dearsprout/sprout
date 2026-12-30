package safeguards

import (
	"context"
	"encoding/json"
	webcap "github.com/dearsprout/sprout/internal/capabilities/web"
	contract "github.com/dearsprout/sprout/internal/security/review"
	web "github.com/dearsprout/sprout/internal/shared/publicweb"
)

// Reader gates complete extracted data before it can enter Feed, workspace or
// conversation prompts, including paths that do not create a tool message.
func Reader(s contract.InjectionReviewer, next func(context.Context, string) (web.Page, error)) func(context.Context, string) (web.Page, error) {
	return func(ctx context.Context, url string) (web.Page, error) {
		page, err := next(ctx, url)
		if err != nil {
			return page.FailureReceipt(url), err
		}
		raw, err := json.Marshal(page)
		if err != nil {
			return web.Page{}, err
		}
		if err := contract.RequirePass(s.ReviewExternal(ctx, contract.ExternalInput{Source: contract.WebSource, ID: url, Tool: "browser.open", Text: string(raw)})); err != nil {
			page.Status, page.Reason = "blocked", "injection_review"
			return page.FailureReceipt(url), err
		}
		return page, nil
	}
}
func Searcher(s contract.InjectionReviewer, next webcap.Searcher) webcap.Searcher {
	if next == nil {
		return nil
	}
	return webcap.SearchFunc(func(ctx context.Context, q webcap.Query) (webcap.Response, error) {
		result, err := next.Search(ctx, q)
		// Keep host-only counts on failure, never unreviewed results or text.
		diagnostics := webcap.Response{Sources: result.Sources}
		if err != nil {
			return diagnostics, err
		}
		clean := make([]webcap.Result, 0, len(result.Results))
		for _, hit := range result.Results {
			raw, err := json.Marshal(hit)
			if err != nil {
				return diagnostics, err
			}
			verdicts, err := s.ReviewExternal(ctx, contract.ExternalInput{Source: contract.WebSource, User: q.Query, Tool: "browser.search", Text: string(raw)})
			if err != nil {
				return diagnostics, err
			}
			if verdicts.Disposition == contract.Pass {
				clean = append(clean, hit)
			}
		}
		if len(result.Results) > 0 && len(clean) == 0 {
			return diagnostics, &contract.Error{Purpose: "injection", Reason: "blocked"}
		}
		result.Results = clean
		return result, nil
	})
}
