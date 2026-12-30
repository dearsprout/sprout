package tools

import (
	"context"
	"encoding/json"

	webcap "github.com/dearsprout/sprout/internal/capabilities/web"
	assistantdata "github.com/dearsprout/sprout/internal/features/roles/contract"
	"github.com/dearsprout/sprout/internal/features/web"
	webdata "github.com/dearsprout/sprout/internal/features/web/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
)

var webSearchFields = []rttool.Field{{Name: "primary_query", Kind: "object", Required: true, Schema: map[string]any{
	"type": "object", "required": []string{"query", "language_code"}, "additionalProperties": false,
	"properties": map[string]any{
		"query": map[string]any{"type": "string"}, "language_code": map[string]any{"type": "string"},
		"since": map[string]any{"type": "string"}, "until": map[string]any{"type": "string"},
	},
}}, {Name: "time_sensitivity", Kind: "string", Schema: map[string]any{"type": "string", "enum": []string{"recent_3d", "recent_14d", "recent_90d", "recent_180d"}}}, {Name: "verticals", Kind: "string_array"}}

func observations(ctx context.Context, work workdata.Work) (webcap.Observations, error) {
	messages, _ := ctx.Value(assistantdata.TranscriptKey{}).([]runagent.Item)
	root := work.DelegationRecipientID == ""
	o := web.Observe(messages, root)
	// A generated child brief cannot authorize its own URLs. InheritedSources
	// was frozen by the host from the parent input and paired tool receipts.
	if root {
		o.URLs = append(o.URLs, webdata.SourceURLs(work.Text)...)
	}
	var inherited []string
	if work.InheritedSources != "" && json.Unmarshal([]byte(work.InheritedSources), &inherited) != nil {
		return o, rttool.InputError("invalid source snapshot")
	}
	o.URLs = append(o.URLs, inherited...)
	return o, nil
}
