// Package safeguards supplies product policies and source provenance to the
// replaceable security module; it does not implement security classification.
package safeguards

import (
	"context"
	"encoding/json"
	"errors"

	browserdata "github.com/dearsprout/sprout/internal/features/browser/contract"
	promptdata "github.com/dearsprout/sprout/internal/features/prompts/contract"
	contract "github.com/dearsprout/sprout/internal/security/review"
)

type Policies struct{ Catalog promptdata.Source }

func (p Policies) Capture(ctx context.Context) (context.Context, error) {
	if p.Catalog == nil {
		return ctx, nil
	}
	return p.Catalog.CaptureIfAbsent(ctx)
}
func (p Policies) Resolve(ctx context.Context, id string) string { return promptdata.Resolve(ctx, id) }

type Materials struct{ Policies Policies }

func (m Materials) Capture(ctx context.Context) (context.Context, error) {
	return m.Policies.Capture(ctx)
}

func (Materials) Split(tool, text string) (string, string, bool) { return BrowserReceipt(tool, text) }
func (Materials) Quarantined(ctx context.Context) string {
	return promptdata.Resolve(ctx, "judgment/quarantined")
}
func (m Materials) Notice(ctx context.Context, id string) string {
	raw, _ := json.Marshal(map[string][]string{"call_references": {id}})
	return m.Quarantined(ctx) + "\n" + string(raw)
}
func FailureMessage(ctx context.Context, err error) string {
	var e *contract.Error
	if errors.As(err, &e) && e.Reason == "blocked" {
		return promptdata.Resolve(ctx, "judgment/blocked-message")
	}
	return promptdata.Resolve(ctx, "judgment/unavailable-message")
}

// Source uses host provenance only. A web result remains web material when
// quoted or passed through a tool; unfamiliar tool names stay untrusted.
func (Materials) Source(tool string, sourceURLs []string, quoted bool) contract.ExternalSource {
	if len(sourceURLs) > 0 || browserdata.IsPageTool(tool) {
		return contract.WebSource
	}
	switch tool {
	case "browser.search", "browser.open", "browser.find", "browser.lookup_citation_url", "browser.research", "browser.browse",
		"browser.report":
		return contract.WebSource
	}
	if quoted {
		return contract.QuotedSource
	}
	return contract.ToolSource
}
