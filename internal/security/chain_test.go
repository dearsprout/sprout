package security

import (
	"context"
	"github.com/dearsprout/sprout/internal/runtime/hook"
	"github.com/dearsprout/sprout/internal/runtime/tool"
	permissions "github.com/dearsprout/sprout/internal/security/review/permission"
	"testing"
)

func TestAuthorizationOrder(t *testing.T) {
	for _, tc := range []struct {
		revoked, grant, human bool
		model                 permissions.Result
		want                  hook.Verdict
	}{
		{true, true, true, permissions.Allow, hook.Deny}, {false, true, true, permissions.Deny, hook.Allow}, {false, false, true, permissions.Deny, hook.Deny}, {false, false, true, permissions.Allow, hook.Allow}, {false, false, true, permissions.AskUser, hook.Wait}, {false, false, false, permissions.AskUser, hook.Deny},
	} {
		cards := 0
		chain := []tool.Authorizer{Revocation(func(context.Context, tool.Action) (bool, error) { return tc.revoked, nil }), Grants(func(context.Context, tool.Action) (bool, error) { return tc.grant, nil }), ModelReview(func(context.Context, tool.Action) (permissions.Result, error) { return tc.model, nil })}
		if tc.human {
			chain = append(chain, HumanApproval(func(context.Context, tool.Action) (string, error) { cards++; return "id", nil }))
		}
		if d := tool.Authorize(t.Context(), tool.Action{}, chain); d.Verdict != tc.want || (cards == 1) != (tc.want == hook.Wait) {
			t.Fatal(tc, d, cards)
		}
	}
}
