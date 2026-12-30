package production

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"strings"

	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/shared/telemetry"
)

// CompletionFeedback is an explicitly safe, product-owned validation receipt.
// Arbitrary errors must never be copied into model history.
type CompletionFeedback interface{ CompletionFeedback() json.RawMessage }
type CompletionError struct{ Feedback json.RawMessage }

func (e *CompletionError) Error() string { return "agent completion rejected" }

func completionFeedback(err error) json.RawMessage {
	var safe CompletionFeedback
	if errors.As(err, &safe) {
		raw := safe.CompletionFeedback()
		if len(raw) <= 16000 && json.Valid(raw) {
			return append(json.RawMessage(nil), raw...)
		}
	}
	return json.RawMessage(`{"error":"invalid_completion","instruction":"submit a valid result in a separate final completion"}`)
}

func (d Definition) reject(ctx context.Context, v runagent.Item, hint json.RawMessage) runagent.Validation {
	stage := d.Role
	if d.TerminalTool != "" {
		stage = path.Base(d.ID)
	}
	telemetry.Logger(ctx).WarnContext(ctx, "feed submission rejected",
		"role", d.Role, "stage", stage, "turn", v.ToolRound,
		"reason", string(hint[:min(len(hint), 256)]), "submission", d.submissionSummary(v))
	return runagent.Validation{Hint: string(hint)}
}

// Only log declared tool names, known field names and sizes. Even keys,
// call IDs and free text in a model response can contain credentials.
func (d Definition) submissionSummary(v runagent.Item) string {
	calls := v.Calls()
	var summary strings.Builder
	fmt.Fprintf(&summary, "text_bytes=%d calls=%d", len(v.Text()), len(calls))
	for _, call := range calls {
		name := "unknown"
		for _, t := range d.Tools {
			if call.Name == t.Schema.Name {
				name = t.Schema.Name
				break
			}
		}
		fmt.Fprintf(&summary, " %s(%d)", name, len(call.Arguments))
		if name == d.TerminalTool {
			var args struct {
				Path   json.RawMessage            `json:"path"`
				Output map[string]json.RawMessage `json:"output"`
			}
			if json.Unmarshal([]byte(call.Arguments), &args) != nil {
				summary.WriteString(" malformed")
			} else {
				if args.Path != nil {
					summary.WriteString(" path")
				}
				for _, field := range []string{"notes", "reason", "findings", "posts", "lookup", "beat", "assignments", "selected", "flags"} {
					if raw := args.Output[field]; raw != nil {
						fmt.Fprintf(&summary, " output.%s(%d)", field, len(raw))
					}
				}
			}
		}
		if summary.Len() > 192 {
			return summary.String()[:189] + "..."
		}
	}
	return summary.String()
}
