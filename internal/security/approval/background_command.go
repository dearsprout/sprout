package approval

import (
	"context"
	"time"

	security "github.com/dearsprout/sprout/internal/security/review"
	p "github.com/dearsprout/sprout/internal/security/review/permission"
	record "github.com/dearsprout/sprout/internal/shared/record"
)

// This route has only two outcomes. A full foreground grant, spoken
// confirmation or fallback card can never authorize unattended execution.
func (d *Dispatcher[W, T]) prepareBackgroundCommand(ctx context.Context, w W, a p.Action, cp T, refresh bool) (p.Authorization, error) {
	store, ok := d.store.(interface {
		dispatchFactsStore[W]
		conversationStore[W]
	})
	if !ok {
		return p.Authorization{Result: p.Deny, Reason: "background_exec_unavailable"}, nil
	}
	facts, prior, err := store.ReadDispatchFacts(ctx, w, a)
	if err != nil {
		return p.Authorization{}, err
	}
	if facts.ExecDenial != "" {
		return p.Authorization{Result: p.Deny, Reason: facts.ExecDenial}, nil
	}
	a.CheckedRevision = facts.PolicyRevision
	a.BackgroundDenial = ""
	commit := func(reason string) (p.Authorization, error) {
		a.BackgroundDenial = reason
		return d.store.PrepareAuthorizedAction(ctx, w, a, cp, func(current p.Facts, op p.Action) p.Result {
			if current != facts || reason != "" || d.evaluate(current, op) == p.Deny {
				return p.Deny
			}
			return p.Allow
		})
	}
	switch {
	case facts.ExecMode != p.Ask:
		return commit("background_exec_disabled")
	case facts.Defaults.Level == p.LevelAsk:
		return commit("background_exec_ask")
	case prior || a.ScreenOnly || a.ExternalWrite || d.evaluate(facts, a) == p.Deny:
		return commit("background_exec_denied")
	case facts.Defaults.Level != p.LevelAuto && facts.Defaults.Level != p.LevelFull:
		return commit("background_exec_unavailable")
	case a.ExecReview.Automatic:
		return commit("")
	case d.review.User == nil || !d.config.Model.Enabled || a.ExecReview.Operation == "":
		return commit("background_exec_unavailable")
	}
	snapshot, err := store.ReadConversation(ctx, w, refresh)
	if err != nil {
		return p.Authorization{}, err
	}
	a.Conversation = &snapshot
	if len(snapshot.Turns) == 0 {
		return commit("background_exec_no_request")
	}
	subject, id := w.ApprovalSubject(), record.NewID()
	reviewCtx, cancel := reviewDeadline(ctx, d.config.Model.ReviewConfig, false)
	defer cancel()
	reviewCtx = security.WithIdentity(reviewCtx, security.Scope{SessionID: subject.SessionID, WorkID: subject.WorkID, CallID: id})
	start := time.Now()
	result, err := d.review.User(reviewCtx, p.UserReview{Conversation: snapshot.Turns, Operation: a.ExecReview.Operation, PreviouslyDenied: facts.PreviouslyDenied, BackgroundSource: snapshot.Source, BackgroundTask: snapshot.Task, WatcherOutput: snapshot.WatcherOutput})
	failed := err != nil || reviewCtx.Err() != nil
	logReview(reviewCtx, d.config.Model.Model, start, result, failed, false)
	if ctx.Err() != nil {
		return p.Authorization{}, ctx.Err()
	}
	switch {
	case failed:
		return commit("background_exec_unavailable")
	case result == p.Allow:
		a.ModelReviewID = id
		return commit("")
	case result == p.Deny:
		return commit("background_exec_denied")
	default:
		return commit("background_exec_uncertain")
	}
}
