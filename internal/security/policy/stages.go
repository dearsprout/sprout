package policy

import (
	"context"
	contract "github.com/dearsprout/sprout/internal/security/review"
)

// StageChecker lets assembly replace one capability without disabling the
// other mandatory checks. All default stages share the same bounded provider.
type StageChecker struct {
	service *Service
	stage   contract.Stage
}

func (s *Service) Checkers() []contract.Checker {
	out := []contract.Checker{}
	for _, stage := range s.Describe().Stages {
		out = append(out, &StageChecker{service: s, stage: stage})
	}
	return out
}
func (c *StageChecker) Describe() contract.Descriptor {
	return c.service.descriptor("review-policies/"+string(c.stage), []contract.Stage{c.stage})
}
func (c *StageChecker) Validate() error {
	return c.service.validate(c.Describe())
}
func (c *StageChecker) Review(ctx context.Context, r contract.Request) (contract.CheckResult, error) {
	if r.Stage != c.stage {
		return contract.CheckResult{}, &contract.Error{Purpose: string(r.Stage), Reason: "unsupported"}
	}
	return c.service.Review(ctx, r)
}
