package security

import (
	"context"
	"errors"
	"testing"

	c "github.com/dearsprout/sprout/internal/security/review"
)

type egressApprovalFixture struct{ calls int }

func (f *egressApprovalFixture) ReviewEgress(context.Context, c.Scope, c.OutboundInput, string) error {
	f.calls++
	return nil
}

func TestConfiguredFailurePoliciesRemainSeparate(t *testing.T) {
	for _, tc := range []struct {
		name       string
		stage      c.Stage
		action     string
		want       c.Disposition
		wantError  bool
		humanCalls int
	}{
		{"injection quarantine", c.External, "quarantine", c.Quarantine, false, 0},
		{"injection block", c.External, "block", c.Block, true, 0},
		{"content hold", c.Generated, "hold", c.Block, true, 0},
		{"egress human", c.Outbound, "human_review", c.Pass, false, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			next := full()
			next.fn = func(context.Context, c.Request) (c.CheckResult, error) {
				return c.CheckResult{}, errors.New("model timeout")
			}
			human := &egressApprovalFixture{}
			checker := ConfiguredChecker{Next: next, Config: c.ReviewConfig{OnError: tc.action}, Human: human}
			result, err := checker.Review(t.Context(), c.Request{Stage: tc.stage, Outbound: &c.OutboundInput{URL: "https://example.org"}})
			if result.Disposition != tc.want || (err != nil) != tc.wantError || human.calls != tc.humanCalls {
				t.Fatalf("result=%+v err=%v human calls=%d", result, err, human.calls)
			}
		})
	}
}
