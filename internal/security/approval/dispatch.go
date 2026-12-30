package approval

import recorderr "github.com/dearsprout/sprout/internal/shared/record"

import (
	"context"
	"errors"
	"time"

	security "github.com/dearsprout/sprout/internal/security/review"
	permissions "github.com/dearsprout/sprout/internal/security/review/permission"
	"github.com/dearsprout/sprout/internal/shared/network"

	"github.com/dearsprout/sprout/internal/shared/telemetry"
	"log/slog"
)

type Request interface{ ApprovalSubject() permissions.Subject }

type DispatchStore[W Request, T any] interface {
	PrepareAuthorizedAction(context.Context, W, permissions.Action, T, permissions.Evaluator) (permissions.Authorization, error)
}
type Dispatcher[W Request, T any] struct {
	builtin  func(string) bool
	logger   *slog.Logger
	store    DispatchStore[W, T]
	evaluate permissions.Evaluator
	review   permissions.ApprovalReviewers
	config   security.ApprovalConfig
}

func NewDispatcher[W Request, T any](store DispatchStore[W, T]) *Dispatcher[W, T] {
	return &Dispatcher[W, T]{store: store, evaluate: Evaluate}
}

func NewDispatcherWithReviewer[W Request, T any](store DispatchStore[W, T], review permissions.WebsiteReviewer) *Dispatcher[W, T] {
	return NewConfiguredDispatcher(store, permissions.ApprovalReviewers{Website: review}, security.DefaultSecurityConfig().Approval)
}

func NewConfiguredDispatcher[W Request, T any](store DispatchStore[W, T], review permissions.ApprovalReviewers, cfg security.ApprovalConfig) *Dispatcher[W, T] {
	d := &Dispatcher[W, T]{store: store, review: review, config: cfg}
	d.evaluate = func(f permissions.Facts, a permissions.Action) permissions.Result {
		if a.Sensitive && cfg.SensitiveActions == "block" {
			return permissions.Deny
		}
		return Evaluate(f, a)
	}
	return d
}

func (d *Dispatcher[W, T]) SetBuiltinConnectorCheck(check func(string) bool) { d.builtin = check }

type dispatchFactsStore[W Request] interface {
	ReadDispatchFacts(context.Context, W, permissions.Action) (permissions.Facts, bool, error)
}

// NewDispatcherWithPolicy replaces policy at explicit server assembly, not through a tool.
func NewDispatcherWithPolicy[W Request, T any](store DispatchStore[W, T], evaluate permissions.Evaluator) *Dispatcher[W, T] {
	return &Dispatcher[W, T]{store: store, evaluate: evaluate}
}
func (d *Dispatcher[W, T]) PrepareDispatch(ctx context.Context, w W, a permissions.Action, cp T) (permissions.Authorization, error) {
	for refresh := false; ; {
		result, err := d.prepare(ctx, w, a, cp, refresh)
		// A settings edit alone must not extend the conversation cutoff.
		if errors.Is(err, permissions.ErrConversationChanged) {
			refresh = true
		} else if !errors.Is(err, permissions.ErrPolicyChanged) || a.CheckedRevision != 0 {
			// A connector planned against an earlier policy must be rebound by
			// its tool, including the method, account, arguments and digest.
			return result, err
		}
		if ctx.Err() != nil {
			return permissions.Authorization{}, ctx.Err()
		}
	}
}

func (d *Dispatcher[W, T]) prepare(ctx context.Context, w W, a permissions.Action, cp T, refresh bool) (permissions.Authorization, error) {
	if d == nil || d.store == nil || d.evaluate == nil {
		return permissions.Authorization{Result: permissions.Deny, Reason: "policy_unavailable"}, recorderr.ErrInvalid
	}
	if d.logger != nil {
		ctx = telemetry.WithLogger(ctx, d.logger)
	}
	subject := w.ApprovalSubject()
	backgroundRead := a.Category == permissions.Connectors && a.BackgroundConnectorRead &&
		d.builtin != nil && d.builtin(a.Origin)
	valid := a.Key != "" && a.Origin != "" && (!subject.Scheduled || subject.BackgroundExec && a.Category == permissions.Exec && a.Name == "process.exec" || backgroundRead || a.Category == permissions.Websites || a.Category == "")
	switch a.Category {
	case permissions.Instance:
		if a.Setup() {
			if !valid || subject.Unattended || a.ScreenOnly || a.Origin != "local" || a.ScopeID != a.Name || a.Preapproval != nil || !a.Sensitive || a.Operation == "" || a.Operation != a.Summary || a.Digest != a.InstanceDigest(subject.SessionID, subject.WorkID, a.Key, a.Arguments) {
				return permissions.Authorization{Result: permissions.Deny, Reason: "invalid_target"}, recorderr.ErrInvalid
			}
			break
		}
		if !valid || subject.Unattended || !a.ScreenOnly || a.Origin != "local" || a.ScopeID != a.Name || a.Digest == [32]byte{} || a.Name != "sprout.set_config" && a.Name != "sprout.restart" && a.Name != "sprout.apply_update" && a.Name != "permission.preapprove" {
			return permissions.Authorization{Result: permissions.Deny, Reason: "invalid_target"}, recorderr.ErrInvalid
		}
		// Instance operations only accept the UI decision stored by DecideApproval.
		return d.store.PrepareAuthorizedAction(ctx, w, a, cp, func(permissions.Facts, permissions.Action) permissions.Result { return permissions.AskUser })
	case "", permissions.Websites:
		valid = valid && a.WindowID != "" && subject.Websites
		a.Category = permissions.Websites
		a.ScopeID = ""
	case permissions.Exec:
		valid = valid && subject.Exec && (a.Name == "process.exec" || a.WatcherReview() && !a.ExecReview.Automatic) && a.ScopeID == "exec" && a.Origin == "local" && a.Sensitive
	case permissions.Connectors:
		valid = valid && a.Name == "connector.invoke" && len(a.ScopeID) == 32 && (subject.Connectors || backgroundRead) && (a.ConnectorMode == permissions.Allow || a.ConnectorMode == permissions.Ask || a.ConnectorMode == permissions.Deny)
	default:
		valid = false
	}
	if !valid {
		return permissions.Authorization{Result: permissions.Deny, Reason: "invalid_target"}, recorderr.ErrInvalid
	}
	// A verified media session replaces only the approval model. The write
	// transaction rechecks the call before committing any dispatch intent.
	a.FullApproved = false
	a.ModelReviewID, a.VoiceCallID, a.Conversation = "", "", nil
	a.VoiceQuestion, a.VoiceClarify, a.AutoApproved = nil, false, false
	if subject.BackgroundExec && a.Category == permissions.Exec {
		if a.Name != "process.exec" {
			return permissions.Authorization{Result: permissions.Deny, Reason: "invalid_target"}, recorderr.ErrInvalid
		}
		return d.prepareBackgroundCommand(ctx, w, a, cp, refresh)
	}
	if live, ok := d.store.(interface {
		ActiveVoiceCall(context.Context, W) (string, error)
	}); ok && !subject.Unattended && !a.Setup() {
		id, err := live.ActiveVoiceCall(ctx, w)
		if err != nil {
			return permissions.Authorization{}, err
		}
		if id != "" {
			a.VoiceCallID = id
			result, err := d.prepareUser(ctx, w, a, cp, refresh)
			if !errors.Is(err, permissions.ErrVoiceEnded) {
				telemetry.Logger(ctx).InfoContext(ctx, "voice authorization dispatch", "work_id", subject.WorkID, "action_key", a.Key, "outcome", result.Result, "reason", result.Reason)
				return result, err
			}
			a.VoiceCallID = "" // Re-enter the full text path after a hangup race.
		}
	}
	evaluate := gate(ctx, d.evaluate, nil, permissions.AskUser)
	if !subject.Unattended && (a.Setup() || a.Category == permissions.Exec || a.Category == permissions.Connectors && a.ConnectorMode == permissions.Ask || a.Category == permissions.Websites && (a.Sensitive || a.ScreenOnly)) {
		return d.prepareUser(ctx, w, a, cp, refresh)
	}
	var blockedReason string
	if d.review.Website != nil && a.Category == permissions.Websites {
		s, ok := d.store.(dispatchFactsStore[W])
		if !ok {
			return permissions.Authorization{Result: permissions.Deny, Reason: "policy_unavailable"}, recorderr.ErrInvalid
		}
		facts, prior, err := s.ReadDispatchFacts(ctx, w, a)
		if err != nil {
			return permissions.Authorization{}, err
		}
		// An existing decision for this call takes precedence over a fresh review.
		// Do not consume a one-shot grant or create a pending row during this read.
		facts = facts.ForTask(subject.Unattended)
		a.CheckedRevision = facts.PolicyRevision
		if !prior && !skipReview(facts.Defaults.Level) && modelEligible(facts, a) {
			var turns []permissions.Turn
			purpose := subject.Purpose
			if !subject.Unattended {
				if store, ok := d.store.(conversationStore[W]); ok {
					snapshot, err := store.ReadConversation(ctx, w, refresh)
					if err != nil {
						return permissions.Authorization{}, err
					}
					a.Conversation = &snapshot
					turns = snapshot.Turns
					purpose = ""
					if len(turns) > 0 {
						purpose = turns[len(turns)-1].Text
					}
				}
			}
			id := recorderr.NewID()
			scene := "chat"
			if subject.Unattended {
				scene = "unattended"
			}
			reviewCtx := security.WithIdentity(ctx, security.Scope{SessionID: subject.SessionID, WorkID: subject.WorkID, CallID: id})
			reviewCtx = telemetry.WithLogger(reviewCtx, telemetry.Logger(ctx).With("work_id", subject.WorkID, "approval_id", id, "scene", scene))
			start := time.Now()
			limited, cancel := reviewDeadline(reviewCtx, d.config.Model.ReviewConfig, false)
			outcome, reviewErr := d.review.Website(limited, permissions.WebsiteReview{
				Unattended: subject.Unattended, PreviouslyDenied: facts.PreviouslyDenied,
				Conversation: turns, UserRequest: purpose, Tool: a.Name, Origin: a.Origin, Navigation: a.Navigation, Context: a.ReviewContext,
			})
			failed := reviewErr != nil || limited.Err() != nil || outcome != permissions.Allow && outcome != permissions.Deny && (outcome != permissions.AskUser || subject.Unattended)
			cancel()
			if ctx.Err() != nil {
				return permissions.Authorization{}, ctx.Err()
			}
			logReview(reviewCtx, d.config.Model.Model, start, outcome, failed, false)
			switch {
			case failed:
				outcome = permissions.AskUser
				if subject.Unattended || d.config.OnModelError == "block" {
					outcome = permissions.Deny
					blockedReason = "website_review_failed"
				}
			case outcome == permissions.AskUser && d.config.OnUncertain == "block":
				outcome = permissions.Deny
			case outcome == permissions.Deny && subject.Unattended:
				blockedReason = "website_review_denied"
			}
			if outcome == permissions.Allow && !subject.Unattended {
				a.ModelReviewID = id
			}
			evaluate = gate(ctx, d.evaluate, &facts, outcome)
		}
	}
	result, err := d.commit(ctx, w, a, cp, evaluate)
	if result.Reason == "policy_denied" && blockedReason != "" {
		result.Reason = blockedReason
	}
	return result, err
}

func ordinaryWebsite(a permissions.Action) bool {
	return a.Category == permissions.Websites && !a.ScreenOnly && !a.Sensitive && !a.ReviewRequired
}

func voicePolicy(base permissions.Evaluator) permissions.Evaluator {
	return func(f permissions.Facts, a permissions.Action) permissions.Result {
		prior := base(f, a)
		if prior == permissions.Deny {
			return prior
		}
		switch {
		case a.Category == permissions.Exec:
			if f.ExecMode == permissions.Ask && a.ExecReview.Automatic {
				return permissions.Allow
			}
		case a.Category == permissions.Connectors && !a.ScreenOnly && !a.ExternalWrite:
			return prior
		case ordinaryWebsite(a):
			if f.SiteRule != permissions.Ask && f.Defaults.Websites != permissions.AskAlways {
				return permissions.Allow
			}
		}
		return permissions.AskUser
	}
}

func modelEligible(f permissions.Facts, a permissions.Action) bool {
	if a.ScreenOnly || a.Sensitive || f.SiteRule == permissions.Deny || f.SiteRule == permissions.Ask || f.Defaults.Websites == permissions.AskAlways {
		return false
	}
	if a.ReviewRequired {
		return true
	}
	return f.SiteRule == "" && !f.WindowGrant && !f.TaskGrant && f.DefaultRuleID == ""
}
func Evaluate(f permissions.Facts, a permissions.Action) permissions.Result {
	if a.Setup() {
		return permissions.AskUser
	}
	if a.Category == permissions.Exec {
		if f.ExecMode != permissions.Ask {
			return permissions.Deny
		}
		if a.ExecReview.Automatic {
			return permissions.Allow
		}
		return permissions.AskUser
	}
	if a.Category == permissions.Connectors {
		switch {
		case a.BackgroundConnectorRead && (a.ConnectorMode != permissions.Allow || f.Defaults.Connectors == permissions.AskAlways):
			return permissions.Deny
		case a.ConnectorMode == permissions.Deny:
			return permissions.Deny
		case a.ScreenOnly || a.ConnectorMode == permissions.Ask || f.Defaults.Connectors == permissions.AskAlways:
			return permissions.AskUser
		default:
			return permissions.Allow
		}
	}
	if a.ScreenOnly && f.SiteRule != permissions.Deny {
		return permissions.AskUser
	}
	if f.TaskGrant && f.Defaults.Websites != permissions.AskAlways && f.SiteRule == "" && !a.ScreenOnly && !a.Sensitive && !a.ReviewRequired {
		return permissions.Allow
	}
	if f.SiteRule == "" && f.DefaultRuleID != "" && f.Defaults.Websites != permissions.AskAlways && !a.ScreenOnly && !a.Sensitive && !a.ReviewRequired {
		return permissions.Allow
	}
	return EvaluateWebsite(f.Defaults.Websites, f.SiteRule, f.WindowGrant, a)
}

func EvaluateWebsite(defaultMode, rule string, activeWindowGrant bool, action permissions.Action) permissions.Result {
	switch {
	case rule == permissions.Deny:
		return permissions.Deny
	case action.Sensitive:
		return permissions.AskUser
	case action.ReviewRequired:
		return permissions.AskUser
	case rule == permissions.Ask:
		return permissions.AskUser
	case defaultMode == permissions.AskAlways:
		return permissions.AskUser
	case rule == permissions.Allow:
		return permissions.Allow
	case activeWindowGrant:
		return permissions.Allow
	default:
		return permissions.AskUser
	}
}

type NavigationStore interface {
	ReadNavigationAuthority(context.Context, string, string, string, string) (permissions.Facts, bool, error)
}

func (d *Dispatcher[W, T]) BrowserNavigationAllowed(ctx context.Context, session, work, window, origin string) (bool, error) {
	s, ok := d.store.(NavigationStore)
	if !ok || d.evaluate == nil {
		return false, network.ErrBlocked
	}
	f, owned, err := s.ReadNavigationAuthority(ctx, session, work, window, origin)
	if err != nil {
		return false, err
	}
	if !owned {
		return false, network.ErrBlocked
	}
	evaluate := d.evaluate
	if f.VoiceCallID != "" {
		evaluate = voicePolicy(evaluate)
	}
	action := permissions.Action{Category: permissions.Websites, Origin: origin, WindowID: window, Navigation: true}
	outcome := evaluate(f, action)
	if outcome == permissions.Deny {
		return false, network.ErrBlocked
	}
	// A full-level dispatch leaves no window grant, so the page it loads and
	// any redirect are checked against the current level instead.
	outcome = full(f, action, outcome)
	return outcome == permissions.Allow || outcome == permissions.AllowFull, nil
}

func (d *Dispatcher[W, T]) SetAuditLogger(log *slog.Logger) { d.logger = log }
