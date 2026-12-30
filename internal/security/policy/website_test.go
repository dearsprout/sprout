package policy

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"testing"

	productsecurity "github.com/dearsprout/sprout/internal/features/safeguards"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	contract "github.com/dearsprout/sprout/internal/security/review"
	p "github.com/dearsprout/sprout/internal/security/review/permission"
	"github.com/dearsprout/sprout/internal/shared/telemetry"
)

func TestWebsiteAuthorizationDecisionProtocol(t *testing.T) {
	for _, tc := range []struct {
		raw    string
		want   p.Result
		failed bool
	}{
		{`{"decision":"allow"}`, p.Allow, false},
		{`{"decision":"deny"}`, p.Deny, false},
		{`{"decision":"ask_user"}`, p.AskUser, false},
		{`{"decision":"uncertain"}`, "", true},
		{`{"decision":"allow","confidence":0.99}`, "", true},
		{`{"decision":"deny","decision":"allow"}`, "", true},
		{"", "", true},
	} {
		t.Run(tc.raw, func(t *testing.T) {
			s := safeService(t, func(llm.Request) (string, error) {
				if tc.raw == "" {
					return " ", nil
				}
				return tc.raw, nil
			})
			got, err := s.ApprovalReviewers(contract.DefaultSecurityConfig().Approval).Website(context.Background(), p.WebsiteReview{UserRequest: "read news", Origin: "https://example.org", Tool: "browser.manage_windows", Navigation: true})
			if got != tc.want || (err != nil) != tc.failed {
				t.Fatal(got, err)
			}
		})
	}
}

type scoredModel struct {
	modelFunc
	scores        contract.DecisionResult
	options       []contract.DecisionOption
	calls         int
	err           error
	policy, input string
}

func (s *scoredModel) Decide(_ context.Context, policy, input string, options []contract.DecisionOption) (contract.DecisionResult, error) {
	s.calls++
	s.policy, s.input, s.options = policy, input, options
	return s.scores, s.err
}
func TestApprovalUsesActualScoresAndKeepsPolicySeparate(t *testing.T) {
	for _, tc := range []struct {
		allow, deny, ask float64
		want             p.Result
	}{{.85, .04, .11, p.Allow}, {.79, .1, .11, p.AskUser}, {.8, .1, .1, p.Allow}, {.7, .25, .05, p.AskUser}} {
		next := &scoredModel{scores: contract.DecisionResult{Answer: "allow", Probabilities: map[string]float64{"allow": tc.allow, "deny": tc.deny, "ask_user": tc.ask}}}
		cfg := contract.DefaultSecurityConfig().Approval
		service := NewConfigured(next, productsecurity.Policies{}, cfg.Model.ReviewConfig)
		got, err := service.ApprovalReviewers(cfg).Website(t.Context(), p.WebsiteReview{UserRequest: "fixture-user-data", Origin: "https://example.org"})
		if err != nil || got != tc.want {
			t.Fatal(got, err)
		}
		if !slices.Equal(next.options, contract.Labels("allow", "deny", "ask_user")) {
			t.Fatal("website options changed", next.options)
		}
		if strings.Contains(next.policy, "fixture-user-data") || !strings.Contains(next.input, "fixture-user-data") {
			t.Fatal("mixed authority and evidence")
		}
	}
}

func TestApprovalClassifierPreservesDenyAndAuditsEveryLabel(t *testing.T) {
	for _, tc := range []struct {
		answer string
		scores map[string]float64
		want   p.Result
	}{
		{"deny", map[string]float64{"deny": .9, "allow": .02, "ask_user": .08}, p.Deny},
		{"ask_user", map[string]float64{"ask_user": .9, "allow": .02, "deny": .08}, p.AskUser},
		{"allow", map[string]float64{"allow": .5, "deny": .2, "ask_user": .3}, p.AskUser},
		{"allow", map[string]float64{"allow": .9, "deny": .02, "ask_user": .08}, p.Allow},
	} {
		t.Run(tc.answer+fmt.Sprint(tc.scores["allow"]), func(t *testing.T) {
			var buf bytes.Buffer
			ctx := telemetry.WithLogger(t.Context(), slog.New(slog.NewJSONHandler(&buf, nil)).With("work_id", "work-fixture", "action_key", "action-fixture"))
			next := &scoredModel{scores: contract.DecisionResult{Answer: tc.answer, Probabilities: tc.scores}}
			cfg := contract.DefaultSecurityConfig().Approval
			got, err := NewConfigured(next, productsecurity.Policies{}, cfg.Model.ReviewConfig).ApprovalReviewers(cfg).Website(ctx, p.WebsiteReview{UserRequest: "PRIVATE_CANARY", Origin: "https://example.org"})
			if err != nil || got != tc.want {
				t.Fatal(got, err)
			}
			log := buf.String()
			for _, field := range []string{"allow_probability", "deny_probability", "ask_user_probability", "allow_threshold", "min_margin", "work-fixture", "action-fixture", `"answer":"` + tc.answer + `"`} {
				if !strings.Contains(log, field) {
					t.Fatal(field, log)
				}
			}
			if strings.Contains(log, "PRIVATE_CANARY") {
				t.Fatal("private input in audit")
			}
		})
	}
}
