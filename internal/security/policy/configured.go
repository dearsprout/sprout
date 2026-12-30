package policy

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	contract "github.com/dearsprout/sprout/internal/security/review"
	permissions "github.com/dearsprout/sprout/internal/security/review/permission"
	"github.com/dearsprout/sprout/internal/shared/redact"
	"github.com/dearsprout/sprout/internal/shared/telemetry"
)

func NewConfigured(next contract.Model, prompts contract.Policies, cfg contract.ReviewConfig) *Service {
	s := New(next, prompts)
	s.budget = &cfg
	return s
}
func (s *Service) Stage(stage contract.Stage) contract.Checker {
	return &StageChecker{service: s, stage: stage}
}
func (s *Service) decision(ctx context.Context, stage, policy, input string, choices []contract.DecisionOption) (contract.DecisionResult, error) {
	next, ok := s.model.(contract.DecisionModel)
	if !ok {
		return contract.DecisionResult{}, errors.New("decision service unavailable")
	}
	call := contract.ReviewCall{Stage: stage, QueueTimeout: 2 * time.Second, InferenceTimeout: 5 * time.Second}
	if s.budget != nil {
		call.QueueTimeout = s.budget.QueueTimeout
		call.InferenceTimeout = s.budget.InferenceTimeout
	}
	identity, _ := json.Marshal(contract.Identity(ctx))
	options, _ := json.Marshal(choices)
	key := sha256.Sum256([]byte(s.cacheNamespace + "\x00" + string(identity) + "\x00" + stage + "\x00" + policy + "\x00" + input + "\x00" + string(options)))
	cache := contract.CacheFrom(ctx)
	if cache != nil {
		if raw, ok := cache.Get(key); ok {
			var result contract.DecisionResult
			if json.Unmarshal([]byte(raw), &result) == nil {
				return result, nil
			}
		}
	}
	result, err := next.Decide(contract.WithReviewCall(ctx, call), policy, input, choices)
	if err == nil && cache != nil {
		raw, _ := json.Marshal(result)
		cache.Put(key, string(raw))
	}
	digest := sha256.Sum256([]byte(policy))
	telemetry.Logger(ctx).InfoContext(ctx, "security classification", "stage", stage, "policy_sha256", fmt.Sprintf("%x", digest), "input_bytes", len(input), "error_kind", failureCode(err))
	return result, err
}
func (s *Service) ApprovalReviewers(cfg contract.ApprovalConfig) permissions.ApprovalReviewers {
	return permissions.ApprovalReviewers{
		Website: func(ctx context.Context, in permissions.WebsiteReview) (permissions.Result, error) {
			return s.reviewWebsite(ctx, cfg, in)
		},
		User: s.UserReviewer(cfg.Model),
	}
}

func (s *Service) reviewWebsite(ctx context.Context, cfg contract.ApprovalConfig, in permissions.WebsiteReview) (permissions.Result, error) {
	const stage = "website_authorization"
	ctx, err := s.context(ctx)
	if err != nil {
		return "", err
	}
	if !in.Unattended {
		in.Conversation = reviewTurns(in.Conversation)
		in.UserRequest = redact.Text(in.UserRequest)
	}
	raw, err := json.Marshal(in)
	if err != nil {
		return "", err
	}
	policy := s.prompts.Resolve(ctx, "judgment/website-authorization")
	labels := contract.Labels(permissions.Allow, permissions.Deny, permissions.AskUser)
	var result permissions.Result
	if _, ok := s.model.(contract.DecisionModel); !ok {
		result, err = s.generatedApproval(ctx, stage, policy, string(raw))
	} else {
		result, err = s.classifyApproval(ctx, stage, policy, string(raw), labels, cfg.Model)
	}
	// Nobody can answer a background task. Keep the third choice for the model:
	// offering only two pushes uncertain cases towards allow.
	if err == nil && in.Unattended && result == permissions.AskUser {
		return permissions.Deny, nil
	}
	return result, err
}

func (s *Service) classifyApproval(ctx context.Context, stage, policy, input string, options []contract.DecisionOption, cfg contract.ApprovalModelConfig) (permissions.Result, error) {
	if len(input) > reviewInputLimit(stage) {
		return "", &contract.Error{Purpose: stage, Reason: "input_budget_exceeded"}
	}
	result, err := s.decision(ctx, stage, policy, input, options)
	if err != nil {
		return "", err
	}
	ps := result.Probabilities
	if len(ps) != len(options) {
		return "", errors.New("invalid approval scores")
	}
	for _, o := range options {
		if _, ok := ps[o.Label]; !ok {
			return "", errors.New("missing approval score")
		}
	}
	margin := ps[permissions.Allow] - max(ps[permissions.Deny], ps[permissions.AskUser])
	outcome := permissions.Result(result.Answer)
	reason := result.Answer
	switch result.Answer {
	case permissions.Allow:
		if ps[permissions.Allow] < cfg.Scores.AllowThreshold || margin < cfg.Scores.MinMargin {
			reason = "below_allow_threshold"
			outcome = permissions.AskUser
		}
	case permissions.Deny, permissions.AskUser:
	default:
		return "", errors.New("invalid approval decision label")
	}
	telemetry.Logger(ctx).InfoContext(ctx, "approval classifier scores", "answer", result.Answer,
		"allow_probability", ps[permissions.Allow], "deny_probability", ps[permissions.Deny], "ask_user_probability", ps[permissions.AskUser],
		"margin", margin, "allow_threshold", cfg.Scores.AllowThreshold, "min_margin", cfg.Scores.MinMargin, "outcome", outcome, "reason", reason)
	return outcome, nil
}

func (s *Service) generatedApproval(ctx context.Context, stage, policy, input string) (permissions.Result, error) {
	raw, err := s.infer(ctx, stage, policy, input)
	if err != nil {
		return "", err
	}
	var result map[string]string
	if err = strictJSON(raw, &result); err != nil {
		return "", invalidResult(stage, stage, "$", jsonFailureRule(err), raw)
	}
	label := result["decision"]
	if len(result) != 1 || label != permissions.Allow && label != permissions.Deny && label != permissions.AskUser {
		return "", invalidResult(stage, stage, "decision", "invalid_enum", raw)
	}
	return permissions.Result(label), nil
}
