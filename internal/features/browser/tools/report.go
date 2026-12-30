package tools

import (
	"context"
	"encoding/json"
	"log/slog"

	browserreportdata "github.com/dearsprout/sprout/internal/features/browser/report/contract"
	assistantdata "github.com/dearsprout/sprout/internal/features/roles/contract"
	tooldata "github.com/dearsprout/sprout/internal/features/tool/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
	"github.com/dearsprout/sprout/internal/shared/toolresult"
)

func (r *Tools) RegisterBrowserReport() {
	r.Add(browserreportdata.BrowserReport, "tools/browser-report", tooldata.Use(tooldata.Serial, tooldata.Report, tooldata.Deferred, tooldata.Standard, tooldata.Show(tooldata.Plain, "整理浏览结果", tooldata.Generic, tooldata.NoActivity)).WithReceipt(tooldata.BrowserSummary), []rttool.Field{
		{Name: "status", Kind: "string", Required: true, Schema: map[string]any{
			"type": "string", "enum": []string{browserreportdata.Completed, browserreportdata.NeedsInput, browserreportdata.Blocked},
		}},
		rttool.Required("summary"),
		{Name: "reason", Kind: "string", Schema: map[string]any{
			"type": "string", "enum": []string{
				"sign_in", "verification", "captcha", "payment", "missing_info", "decision", "approval_denied", "declined",
				"account_not_connected", "ineligible", "not_published", "unavailable", "sold_out", "result_unverified",
				"site_error", "browser_error", "access_limited", "automation_blocked", "agent_not_allowed", "other",
			},
		}},
		{Name: "products", Kind: "object_array", Schema: browserReportProductsSchema()},
		{Name: "artifacts", Kind: "string_array"},
	}, BrowserReport)
	e := r.Entries.Get(browserreportdata.BrowserReport)
	e.Validate = ValidateReport
	r.Entries.Set(browserreportdata.BrowserReport, e)
}

// A report is a validated declaration. The execution owner must atomically save
// the report receipt and settle the task; calling this handler alone ends nothing.
func BrowserReport(ctx context.Context, w assistantdata.Invocation, _ rttool.Arguments) (any, error) {
	if w.Kind != workdata.KindSubagent || w.DelegationRole != workdata.DelegationBrowser || w.DelegationContinuation || w.Scheduled {
		return nil, rttool.InputError("browser.report is available only to a delegated browser task")
	}
	report, repair, err := browserreportdata.ParseModelInput(w.Call.Arguments)
	if err != nil {
		return nil, rttool.InputError(err.Error())
	}
	if repair != "" {
		slog.Info("browser report envelope repaired", "repair", repair, "call_id", w.Call.ID)
	}
	if err := validateReportEvidence(ctx, report); err != nil {
		return nil, err
	}
	return report, nil
}

func validateReportEvidence(ctx context.Context, report browserreportdata.Report) error {
	if len(report.Products) == 0 && len(report.Artifacts) == 0 {
		return nil
	}
	messages, _ := ctx.Value(assistantdata.TranscriptKey{}).([]runagent.Item)
	observed := map[string]bool{}
	artifacts := map[string]bool{}
	var collect func(any)
	collect = func(v any) {
		switch x := v.(type) {
		case map[string]any:
			for k, value := range x {
				if str, ok := value.(string); ok {
					switch k {
					case "url", "href", "image_url", "ref", "receipt", "image":
						observed[str] = true
					case "artifact_id", "artifactId":
						artifacts[str] = true
					}
				}
				collect(value)
			}
		case []any:
			for _, item := range x {
				collect(item)
			}
		}
	}
	for _, m := range messages {
		if m.Role == "tool" && m.ToolOutcome == toolresult.ToolCompleted {
			var body any
			if json.Unmarshal([]byte(m.Text()), &body) == nil {
				collect(body)
			}
		}
	}
	for _, p := range report.Products {
		if !observed[p.URL] || !observed[p.ImageURL] {
			return rttool.InputError("product URL and image must come from observed tool evidence")
		}
		for _, ref := range p.Evidence {
			if !observed[ref] {
				return rttool.InputError("product evidence is not from this browser task")
			}
		}
	}
	for _, id := range report.Artifacts {
		if !artifacts[id] {
			return rttool.InputError("artifact is not from this browser task")
		}
	}
	return nil
}

func browserReportProductsSchema() map[string]any {
	props := map[string]any{}
	for _, k := range []string{"name", "url", "image_url", "brand", "price", "sale_price", "currency"} {
		props[k] = map[string]any{"type": "string", "minLength": 1}
	}
	props["availability"] = map[string]string{"const": "in_stock"}
	props["evidence"] = map[string]any{"type": "array", "minItems": 1, "items": map[string]string{"type": "string"}}
	return map[string]any{"type": "array", "items": map[string]any{"type": "object", "properties": props, "required": []string{"name", "url", "image_url", "availability"}, "additionalProperties": false}}
}

func ValidateReport(fields []rttool.Field, call rttool.Call) (rttool.Arguments, error) {
	if call.Name != browserreportdata.BrowserReport {
		return rttool.ParseArguments(fields, call.Arguments)
	}
	if len(call.Arguments) > rttool.MaxToolArguments {
		return nil, rttool.InputError("tool arguments exceed the size limit")
	}
	report, _, err := browserreportdata.ParseModelInput(call.Arguments)
	if err != nil {
		return nil, rttool.InputError(err.Error())
	}
	raw, err := json.Marshal(report)
	if err != nil {
		return nil, err
	}
	return rttool.ParseArguments(fields, string(raw))
}
