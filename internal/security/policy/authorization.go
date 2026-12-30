package policy

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	contract "github.com/dearsprout/sprout/internal/security/review"
	permissions "github.com/dearsprout/sprout/internal/security/review/permission"
	"github.com/dearsprout/sprout/internal/shared/redact"
)

// Each choice description comes from the captured policy, including instance
// amendments. A malformed override must never silently drop a choice.
func userChoices(policy string) (string, []contract.DecisionOption, error) {
	instructions, body, ok := strings.Cut(policy, "## 判定结果")
	if !ok {
		return "", nil, errors.New("missing user authorization decision criteria")
	}
	body, _, _ = strings.Cut(body, "## 输出格式")
	options := contract.Labels(permissions.Allow, permissions.Deny, permissions.AskUser)
	for i, o := range options {
		_, after, found := strings.Cut(body, "（\x60"+o.Label+"\x60）")
		description, _, _ := strings.Cut(after, "\n### ")
		if !found || strings.TrimSpace(description) == "" {
			return "", nil, errors.New("invalid user authorization decision criteria")
		}
		options[i].Description = strings.TrimSpace(description)
	}
	return strings.TrimSpace(instructions), options, nil
}

const userStage = "user_authorization"

// A user can paste the very same command into chat. Mask those copies
// too, while preserving the untouched snapshot for the dispatch check.
func reviewTurns(turns []permissions.Turn) []permissions.Turn {
	out := slices.Clone(turns)
	for i := range out {
		out[i].Text = redact.Text(out[i].Text)
	}
	return out
}

func (s *Service) UserReviewer(cfg contract.ApprovalModelConfig) func(context.Context, permissions.UserReview) (permissions.Result, error) {
	return func(ctx context.Context, in permissions.UserReview) (permissions.Result, error) {
		ctx, err := s.context(ctx)
		if err != nil {
			return "", err
		}
		in.Conversation = reviewTurns(in.Conversation)
		in.Question = redact.Text(in.Question)
		in.BackgroundTask = redact.Text(in.BackgroundTask)
		in.WatcherOutput = redact.Text(in.WatcherOutput)
		raw, err := json.Marshal(in)
		if err != nil {
			return "", err
		}
		policy := s.prompts.Resolve(ctx, "judgment/user-authorization")
		if _, ok := s.model.(contract.DecisionModel); !ok {
			return s.generatedApproval(ctx, userStage, policy, string(raw))
		}
		instructions, options, err := userChoices(policy)
		if err != nil {
			return "", err
		}
		return s.classifyApproval(ctx, userStage, instructions, string(raw), options, cfg)
	}
}
