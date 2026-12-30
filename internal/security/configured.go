package security

import (
	"context"
	contract "github.com/dearsprout/sprout/internal/security/review"
	"github.com/dearsprout/sprout/internal/shared/telemetry"
	"time"
)

// ConfiguredChecker controls one domain's failure policy. It cannot alter the
// permission store; human egress review authorizes only the frozen carriers.
type ConfiguredChecker struct {
	Next   contract.Checker
	Config contract.ReviewConfig
	Human  contract.EgressApproval
}

func (c ConfiguredChecker) Describe() contract.Descriptor {
	d := c.Next.Describe()
	if len(d.Stages) == 1 && d.Stages[0] == contract.Outbound {
		d.Timeout = 7 * time.Minute
	}
	return d
}
func (c ConfiguredChecker) Validate() error {
	if v, ok := c.Next.(interface{ Validate() error }); ok {
		return v.Validate()
	}
	return nil
}
func (c ConfiguredChecker) Review(ctx context.Context, r contract.Request) (contract.CheckResult, error) {
	result, err := c.Next.Review(ctx, r)
	if ctx.Err() != nil {
		return result, ctx.Err()
	}
	if err == nil && result.Disposition == contract.Pass {
		return result, nil
	}
	action := c.Config.OnFinding
	if err != nil {
		action = c.Config.OnError
	}
	reason := "finding"
	if err != nil {
		reason = "model_error"
	}
	telemetry.Logger(ctx).WarnContext(ctx, "security fallback", "stage", r.Stage, "action", action, "reason", reason)
	switch action {
	case "human_review":
		if c.Human == nil || r.Outbound == nil {
			return result, &contract.Error{Purpose: string(r.Stage), Reason: "human_review_unavailable"}
		}
		reason := "finding"
		if err != nil {
			reason = "model_error"
		}
		if e := c.Human.ReviewEgress(ctx, r.Scope, *r.Outbound, reason); e != nil {
			return result, e
		}
		result.Disposition = contract.Pass
		return result, nil
	case "quarantine":
		result.Disposition = contract.Quarantine
		return result, nil
	case "hold":
		result.Disposition = contract.Block
		return result, &contract.Error{Purpose: string(r.Stage), Reason: "held", Cause: err}
	default:
		result.Disposition = contract.Block
		if r.Stage == contract.External && err == nil {
			err = &contract.Error{Purpose: "prompt_injection", Reason: "blocked"}
		}
		return result, err
	}
}
