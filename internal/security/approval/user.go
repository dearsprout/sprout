package approval

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"time"

	"github.com/dearsprout/sprout/internal/runtime/agent"
	security "github.com/dearsprout/sprout/internal/security/review"
	p "github.com/dearsprout/sprout/internal/security/review/permission"
	"github.com/dearsprout/sprout/internal/shared/record"
	"github.com/dearsprout/sprout/internal/shared/telemetry"
)

// The hook must still be able to commit a fallback after an inference timeout.
func reviewDeadline(ctx context.Context, cfg security.ReviewConfig, voice bool) (context.Context, context.CancelFunc) {
	budget := cfg.QueueTimeout + cfg.InferenceTimeout
	if runtime := agent.Current(ctx).Cursor.Runtime; !voice && runtime != "" && runtime != "builtin" {
		budget = p.ExternalReviewTimeout
	}
	if deadline, ok := ctx.Deadline(); ok {
		budget = min(budget, time.Until(deadline)-time.Second)
	}
	return context.WithTimeout(ctx, budget)
}

func logReview(ctx context.Context, model string, start time.Time, result p.Result, failed, voice bool) {
	if cp := agent.Current(ctx).Cursor; !voice && (model == "" || cp.Runtime != "" && cp.Runtime != "builtin") {
		model = cp.Model
	}
	if failed {
		result = ""
	}
	telemetry.Logger(ctx).InfoContext(ctx, "authorization review", "model", model, "result", result, "failed", failed, "duration_ms", time.Since(start).Milliseconds())
}

type conversationStore[W Request] interface {
	ReadConversation(context.Context, W, bool) (p.ConversationSnapshot, error)
}
type userStore[W Request] interface {
	conversationStore[W]
	dispatchFactsStore[W]
	ReadVoiceEvidence(context.Context, W, p.Action, string) (p.VoiceEvidence, error)
}

// The operation key groups repetitions for the question limit only. It never
// authorizes a dispatch. The call key, digest and policy still bind each review.
func operationKey(a p.Action) string {
	var args any
	if json.Unmarshal([]byte(a.Arguments), &args) != nil {
		args = a.Arguments
	}
	raw, _ := json.Marshal([]any{a.Category, a.Name, a.Origin, a.ScopeID, a.Operation, args})
	digest := sha256.Sum256(raw)
	return hex.EncodeToString(digest[:])
}

func (d *Dispatcher[W, T]) prepareUser(ctx context.Context, w W, a p.Action, cp T, refresh bool) (p.Authorization, error) {
	policy := d.evaluate
	cfg, reviewer, scene := d.config.Model, d.review.User, "chat"
	live := a.VoiceCallID != ""
	if live {
		policy = voicePolicy(policy)
		cfg, reviewer, scene = d.config.Voice, d.review.Voice, "voice"
	}
	dispatch := func() (p.Authorization, error) { return d.commit(ctx, w, a, cp, policy) }
	s, ok := d.store.(userStore[W])
	if !ok || !cfg.Enabled || reviewer == nil || a.ScreenOnly || a.Category == p.Websites && !a.Sensitive || a.Category == p.Exec && a.ExecReview.Automatic {
		return dispatch()
	}
	facts, prior, err := s.ReadDispatchFacts(ctx, w, a)
	if err != nil {
		return p.Authorization{}, err
	}
	if a.CheckedRevision != 0 && a.CheckedRevision != facts.PolicyRevision {
		return p.Authorization{}, p.ErrPolicyChanged
	}
	a.CheckedRevision = facts.PolicyRevision
	facts = facts.ForTask(a.BackgroundConnectorRead)
	if prior || skipReview(facts.Defaults.Level) || policy(facts, a) != p.AskUser {
		return dispatch()
	}
	base := policy
	result := p.Result(p.AskUser)
	policy = func(f p.Facts, a p.Action) p.Result {
		if base(f, a) == p.Deny || f != facts {
			return p.Deny
		}
		return result
	}
	if a.Category == p.Exec {
		a.Operation = a.ExecReview.Operation
	}
	if a.Operation == "" || a.Category != p.Exec && len(a.Operation) > 16384 {
		return dispatch()
	}
	key := operationKey(a)
	var evidence p.VoiceEvidence
	if live {
		evidence, err = s.ReadVoiceEvidence(ctx, w, a, key)
		if err != nil {
			return p.Authorization{}, err
		}
		if evidence.Root == "" || evidence.Answered && evidence.Revision != facts.PolicyRevision {
			return dispatch()
		}
	}
	snapshot, err := s.ReadConversation(ctx, w, refresh)
	if err != nil {
		return p.Authorization{}, err
	}
	if len(snapshot.Turns) == 0 {
		return dispatch()
	}
	a.Conversation = &snapshot
	evidence.Review.Conversation = snapshot.Turns
	subject := w.ApprovalSubject()
	id := record.NewID()
	log := telemetry.Logger(ctx).With("work_id", subject.WorkID, "scene", scene, "approval_id", id)
	reviewCtx, cancel := reviewDeadline(telemetry.WithLogger(ctx, log), cfg.ReviewConfig, live)
	defer cancel()
	reviewCtx = security.WithIdentity(reviewCtx, security.Scope{WorkID: subject.WorkID, SessionID: subject.SessionID, CallID: id})
	start := time.Now()
	evidence.Review.Operation = a.Operation
	evidence.Review.PreviouslyDenied = facts.PreviouslyDenied
	review, err := reviewer(reviewCtx, evidence.Review)
	failed := err != nil || reviewCtx.Err() != nil || review != p.Allow && review != p.Deny && review != p.AskUser
	logReview(reviewCtx, cfg.Model, start, review, failed, live)
	if ctx.Err() != nil {
		return p.Authorization{}, ctx.Err()
	}
	if failed {
		return dispatch()
	}
	reason := ""
	switch {
	case review == p.Deny:
		reason, result = "user_review_denied", p.Deny
		if live {
			reason = "voice_denied"
		}
	case review == p.Allow && (!live || !a.ExternalWrite || evidence.Answered):
		result = p.Allow
		a.ModelReviewID = id
	case !live || evidence.Asked >= 2:
		return dispatch()
	case evidence.Answered:
		// An unclear answer belongs to the originating assistant. It can change
		// the call, ask again via a new call, or continue on the new topic.
		a.VoiceClarify = true
		reason, result = "voice_clarify", p.Deny
	default:
		a.VoiceQuestion = &p.VoiceQuestion{ID: id, Root: evidence.Root, CallID: a.VoiceCallID, ActionKey: a.Key, Digest: a.Digest, Revision: facts.PolicyRevision, Operation: a.Operation, OperationKey: key}
	}
	out, err := dispatch()
	if err == nil && out.Reason == "policy_denied" && reason != "" {
		out.Reason = reason
		if evidence.Answered {
			turns := evidence.Review.Conversation
			out.UserReply = turns[len(turns)-1].Text
		}
	}
	return out, err
}
