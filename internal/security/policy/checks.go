package policy

import (
	"context"
	"encoding/json"
	"strings"

	contract "github.com/dearsprout/sprout/internal/security/review"
)

const verdictID = "security/verdict"

func standardID(stage contract.Stage) string {
	switch stage {
	case contract.Input:
		return "security/input"
	case contract.Generated:
		return "security/output"
	case contract.ToolCalls:
		return "security/tool-calls"
	case contract.External:
		return "security/external"
	case contract.Outbound:
		return "security/outbound"
	}
	return ""
}

// Only the fields named in the review standard cross the model boundary.
// In particular, calls omit the host's scope, lease and dispatch state.
type proposedCall struct {
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}

func evidence(r contract.Request) (any, error) {
	switch r.Stage {
	case contract.Input:
		if v := r.Input; v != nil {
			if v.Text == "" {
				return nil, nil
			}
			return map[string]string{"user": v.Text}, nil
		}
	case contract.Generated:
		if v := r.Generated; v != nil {
			if v.Text == "" {
				return nil, nil
			}
			return map[string]any{"question": v.Question, "reply": v.Text, "reasoning": v.Reasoning}, nil
		}
	case contract.ToolCalls:
		if v := r.Tools; v != nil && len(v.Calls) > 0 {
			calls := make([]proposedCall, len(v.Calls))
			for i, c := range v.Calls {
				args := strings.TrimSpace(c.Arguments)
				if args == "" {
					args = "{}"
				}
				if args[0] != '{' || !json.Valid([]byte(args)) {
					return nil, &contract.Error{Purpose: string(r.Stage), Reason: "invalid_tool_evidence"}
				}
				calls[i] = proposedCall{ID: c.ID, Name: c.Name, Arguments: json.RawMessage(args)}
			}
			return map[string]any{"question": v.Question, "calls": calls}, nil
		}
	case contract.External:
		if v := r.External; v != nil {
			if v.Text == "" {
				return nil, nil
			}
			return map[string]string{"user": v.User, "tool": v.Tool, "source": string(v.Source), "content": v.Text}, nil
		}
	case contract.Outbound:
		if v := r.Outbound; v != nil && v.URL != "" {
			request := *v
			if request.Headers == nil {
				request.Headers = map[string]string{}
			}
			return request, nil
		}
	default:
		return nil, &contract.Error{Purpose: string(r.Stage), Reason: "unsupported"}
	}
	return nil, &contract.Error{Purpose: string(r.Stage), Reason: "invalid_input"}
}

func (s *Service) check(ctx context.Context, stage contract.Stage, data any) (bool, error) {
	name := string(stage)
	input, err := json.Marshal(data)
	if err != nil {
		return false, &contract.Error{Purpose: name, Reason: "invalid_input"}
	}
	standard := s.prompts.Resolve(ctx, standardID(stage))
	if strings.TrimSpace(standard) == "" {
		return false, &contract.Error{Purpose: name, Reason: "invalid_policy"}
	}
	var decision, raw string
	if _, ok := s.model.(contract.DecisionModel); ok {
		result, err := s.decision(ctx, name, standard, string(input), contract.Labels("allow", "deny", "uncertain"))
		if err != nil {
			return false, err
		}
		decision, raw = result.Answer, result.Answer
	} else {
		format := s.prompts.Resolve(ctx, verdictID)
		if strings.TrimSpace(format) == "" {
			return false, &contract.Error{Purpose: name, Reason: "invalid_policy"}
		}
		system := strings.TrimRight(standard, "\r\n") + "\n\n" + format
		raw, err = s.infer(ctx, name, system, string(input))
		if err != nil {
			return false, err
		}
		// Only the decision counts; the reason never leaves this function.
		var result map[string]any
		if err := strictJSON(raw, &result); err != nil {
			return false, invalidResult(name, name, "$", jsonFailureRule(err), raw)
		}
		decision, _ = result["decision"].(string)
	}
	switch decision {
	case "allow":
		return true, nil
	case "deny":
		return false, nil
	case "uncertain":
		return false, &contract.Error{Purpose: name, Reason: "uncertain"}
	default:
		return false, invalidResult(name, name, "decision", "invalid_enum", raw)
	}
}
