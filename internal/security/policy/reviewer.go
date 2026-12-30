package policy

import (
	"context"
	"time"

	contract "github.com/dearsprout/sprout/internal/security/review"
)

type traceKey struct{}

func (s *Service) Describe() contract.Descriptor {
	stages := []contract.Stage{contract.Input, contract.Generated, contract.ToolCalls, contract.External, contract.Outbound}
	return s.descriptor("review-policies", stages)
}

func (s *Service) descriptor(id string, stages []contract.Stage) contract.Descriptor {
	d := contract.Descriptor{ID: id, Version: "2", Stages: stages, Timeout: 3 * time.Minute, MaxInputBytes: maxReviewBytes}
	for _, stage := range stages {
		d.PolicyIDs = append(d.PolicyIDs, standardID(stage))
	}
	if _, ok := s.model.(contract.DecisionModel); !ok {
		d.PolicyIDs = append(d.PolicyIDs, verdictID)
	}
	return d
}

func (s *Service) Review(ctx context.Context, r contract.Request) (contract.CheckResult, error) {
	result := contract.CheckResult{Disposition: contract.Block}
	ctx, err := s.context(ctx)
	if err != nil {
		return result, err
	}
	data, err := evidence(r)
	if err != nil {
		return result, err
	}
	pass := true
	if data != nil {
		ctx = context.WithValue(ctx, traceKey{}, &result.Policies)
		pass, err = s.check(ctx, r.Stage, data)
	}
	if err == nil {
		if pass {
			result.Disposition = contract.Pass
		} else if r.Stage == contract.External {
			result.Disposition = contract.Quarantine
		}
	}
	return result, err
}

// Validate checks local assembly without probing a remote service.
func (s *Service) Validate() error {
	if s == nil {
		return &contract.Error{Purpose: "configuration", Reason: "unavailable"}
	}
	return s.validate(s.Describe())
}

func (s *Service) validate(d contract.Descriptor) error {
	if s.model == nil || s.prompts == nil {
		return &contract.Error{Purpose: "configuration", Reason: "unavailable"}
	}
	ctx, err := s.context(context.Background())
	if err != nil {
		return err
	}
	for _, id := range d.PolicyIDs {
		if id == "" || s.prompts.Resolve(ctx, id) == "" {
			return &contract.Error{Purpose: "configuration", Reason: "invalid_policy"}
		}
	}
	return nil
}
