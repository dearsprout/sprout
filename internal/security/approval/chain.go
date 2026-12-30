package approval

import (
	"context"

	"github.com/dearsprout/sprout/internal/runtime/hook"
	"github.com/dearsprout/sprout/internal/runtime/tool"
	"github.com/dearsprout/sprout/internal/security"
	permissions "github.com/dearsprout/sprout/internal/security/review/permission"
)

func skipReview(level permissions.Level) bool {
	return level == permissions.LevelAsk || level == permissions.LevelFull
}

// Normalize the fresh transaction snapshot before comparing it to preflight.
func (d *Dispatcher[W, T]) commit(ctx context.Context, w W, a permissions.Action, cp T, policy permissions.Evaluator) (permissions.Authorization, error) {
	unattended := w.ApprovalSubject().Unattended || a.BackgroundConnectorRead
	return d.store.PrepareAuthorizedAction(ctx, w, a, cp, func(f permissions.Facts, a permissions.Action) permissions.Result {
		f = f.ForTask(unattended)
		return full(f, a, policy(f, a))
	})
}

func full(f permissions.Facts, a permissions.Action, result permissions.Result) permissions.Result {
	if result == permissions.AskUser && f.Defaults.Level == permissions.LevelFull && !a.ScreenOnly {
		if a.Setup() {
			return permissions.AllowFull
		}
		switch a.Category {
		case permissions.Exec, permissions.Connectors, permissions.Websites:
			return permissions.AllowFull
		}
	}
	return result
}

// gate is evaluated under the dispatch transaction. The store creates the
// bound card in the same transaction when the last check requests a wait.
// Remote classification always runs before acquiring this transaction.
func gate(ctx context.Context, policy permissions.Evaluator, reviewed *permissions.Facts, review permissions.Result) permissions.Evaluator {
	return func(f permissions.Facts, a permissions.Action) permissions.Result {
		prior := policy(f, a)
		if prior != permissions.Deny && a.ModelReviewID != "" && reviewed != nil && *reviewed != f {
			return permissions.AskUser
		}
		use := prior != permissions.Deny && reviewed != nil && f == *reviewed && modelEligible(f, a)
		target := tool.Action{Target: a.Origin, Summary: a.Summary}
		target.Name, target.Arguments = a.Name, a.Arguments
		chain := []tool.Authorizer{
			security.Revocation(func(context.Context, tool.Action) (bool, error) { return !use && prior == permissions.Deny, nil }),
			security.Grants(func(context.Context, tool.Action) (bool, error) { return !use && prior == permissions.Allow, nil }),
			security.ModelReview(func(context.Context, tool.Action) (permissions.Result, error) {
				if use {
					return review, nil
				}
				return permissions.AskUser, nil
			}),
			security.HumanApproval(func(context.Context, tool.Action) (string, error) { return a.Key, nil }),
		}
		switch tool.Authorize(ctx, target, chain).Verdict {
		case hook.Wait:
			return permissions.AskUser
		case hook.Allow:
			return permissions.Allow
		default:
			return permissions.Deny
		}
	}
}
