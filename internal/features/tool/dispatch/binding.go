package dispatch

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	browsercontract "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
	skills "github.com/dearsprout/sprout/internal/capabilities/skill"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	assistantdata "github.com/dearsprout/sprout/internal/features/roles/contract"
	skillcontext "github.com/dearsprout/sprout/internal/features/skills"
	tooldata "github.com/dearsprout/sprout/internal/features/tool/contract"
	"github.com/dearsprout/sprout/internal/features/tool/discovery"
	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/hook"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	rendered "github.com/dearsprout/sprout/internal/runtime/prompt"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
	permissions "github.com/dearsprout/sprout/internal/security/review/permission"
	"github.com/dearsprout/sprout/internal/shared/toolresult"
)

type registrar struct{ *assistantdata.Role }

// A hangup during voice review can require a second, text-only review.
// Leave the hook time to commit a fallback even when that review times out.
func approvalHookTimeout(runtime string) time.Duration {
	const local = 26 * time.Second
	if runtime != "" && runtime != "builtin" {
		return local + permissions.ExternalReviewTimeout
	}
	return local
}

func (r *registrar) Resolve(ctx context.Context, items []agent.Item) ([]agent.Item, error) {
	w := r.Work
	w.Model = agent.Current(ctx).Cursor.Model
	return r.Registry.ResolveModelImages(ctx, w, CurrentImages(items))
}

// DeclareTools attaches the host's work-scoped registrations to one agent.
func DeclareTools(ctx context.Context, role *assistantdata.Role, discover bool) error {
	r := &registrar{Role: role}
	reg := rttool.NewRegistry()
	reg.Recover = r.recover
	r.Agent.Registry = reg
	r.Agent.Resolver = r
	r.Agent.ReviewInput = append(r.Agent.ReviewInput, func(ctx context.Context, in agent.InputReview) (hook.Decision, error) {
		return hook.Decision{Verdict: hook.Next}, r.Skills.CheckUses(ctx, skillcontext.SkillUses(in.Items))
	})
	if discover {
		reg.ResolveUndeclared = r.resolveUndeclared
		r.Static(r.Registry.NamespaceGuidance(ctx, r.Work))
		r.Agent.AddDynamic(agent.Fragment{ID: "skills"}, func(ctx context.Context, in rendered.RenderInput) (string, error) {
			items := agent.Current(ctx).Items
			catalog, err := r.Skills.ForModel(ctx, skillcontext.SkillUses(items))
			if err != nil {
				return "", err
			}
			catalog = slices.DeleteFunc(catalog, func(s skills.Skill) bool {
				return !slices.ContainsFunc(r.SkillNames, func(n string) bool { return n == "*" || hook.Match(n, s.ID) })
			})
			return skillcontext.SkillGuidance(ctx, "", catalog), nil
		})
	}
	r.Agent.Authorize = append(r.Agent.Authorize, func(ctx context.Context, a rttool.Action) (hook.Decision, error) {
		if !r.Allowed(ctx, a.Call) {
			return hook.Decision{Verdict: hook.Deny}, nil
		}
		return hook.Decision{Verdict: hook.Allow}, r.Skills.CheckUses(ctx, skillcontext.SkillUses(agent.Current(ctx).Items))
	})
	for _, spec := range r.Registry.Specs(ctx, r.Work) {
		c := rttool.Call{ToolCall: llm.ToolCall{Name: spec.Name}}
		raw, _ := json.Marshal(spec)
		entry, ok := r.Registry.LookupEntry(spec.Name)
		if !ok || !entry.Valid(spec.Name) {
			return fmt.Errorf("missing declaration for %s", spec.Name)
		}
		def := rttool.Definition{Tool: spec, Version: fmt.Sprintf("%x", sha256.Sum256(raw)), Discovery: spec.Name == discovery.LoadToolNamespace, Timeout: entry.RuntimeTimeout(r.Agent.Model.Runtime)}
		def.Annotations = r.Registry.Annotations(r.Work, c)
		var hookTimeout time.Duration
		if entry.Approval != nil {
			hookTimeout = approvalHookTimeout(r.Agent.Model.Runtime)
		}
		def.ArgumentLimit = entry.ArgumentLimit
		if entry.Approval == nil && entry.Bind == nil && entry.Resolve == nil {
			def.BatchSize = entry.BatchSize
		}
		if entry.Guidance != nil {
			r.Agent.AddDynamic(agent.Fragment{ID: "tool/" + c.Name}, func(ctx context.Context, in rendered.RenderInput) (string, error) {
				// A child can discover its authorized tools later in the turn.
				discoverable := discover && in.Tools[discovery.LoadToolNamespace]
				if !(in.Tools[c.Name] || discoverable) || !r.Allowed(ctx, c) {
					return "", nil
				}
				return entry.Guidance(ctx, r.Work), nil
			})
		}
		if discover && !entry.Resident(r.Work.InteractiveChat()) {
			def.DeferredNamespace = entry.Namespace()
			def.Advertise = func(ctx context.Context) bool {
				return discovery.Discovered(entry.Namespace(), agent.Current(ctx).Items)
			}
		}
		var approval permissions.Action
		r.Agent.Hooks = append(r.Agent.Hooks, hook.Hook{Event: hook.PreToolUse, Timeout: hookTimeout, Match: spec.Name, Handler: func(ctx context.Context, e hook.Payload) (hook.Decision, error) {
			call := rttool.Call{ToolCall: llm.ToolCall{ID: e.CallID, Name: e.Tool, Arguments: string(e.Arguments)}, Step: e.Step}
			return r.before(ctx, call, &approval)
		}})
		def.Handler = r.Registry.Handler(spec.Name, r.Work, &approval, r.Skills.CheckUses, skillcontext.SkillUses)

		if err := reg.Register(def); err != nil {
			return err
		}
	}
	return nil
}

// A namespace wrapper is only a hint about the intended tool. Keep the
// original call and its request-scoped version untouched, including on replay.
func (r *registrar) resolveUndeclared(ctx context.Context, call rttool.Call) (string, string) {
	loader := rttool.Call{ToolCall: llm.ToolCall{Name: discovery.LoadToolNamespace}}
	if agent.Current(ctx).Cursor.Versions[loader.Name] == "" || !r.Allowed(ctx, loader) || call.Name == loader.Name {
		return "", ""
	}
	if _, ok := r.Registry.LookupEntry(call.Name); !ok {
		var wrapper struct {
			Name      string
			Arguments json.RawMessage
		}
		if json.Unmarshal([]byte(call.Arguments), &wrapper) != nil || wrapper.Name == "" {
			return "", ""
		}
		e, found := r.Registry.LookupEntry(wrapper.Name)
		if !found || e.Namespace() != call.Name {
			wrapper.Name = call.Name + "." + wrapper.Name
			e, found = r.Registry.LookupEntry(wrapper.Name)
		}
		if !found || e.Namespace() != call.Name || wrapper.Name == loader.Name {
			return "", ""
		}
		call.Name = wrapper.Name
		// The skill allowlist is keyed by id, including for nested JSON strings.
		if len(wrapper.Arguments) != 0 {
			if json.Unmarshal(wrapper.Arguments, &call.Arguments) != nil {
				call.Arguments = string(wrapper.Arguments)
			}
		}
	}
	if !r.Allowed(ctx, call) {
		return "", ""
	}
	entry, _ := r.Registry.LookupEntry(call.Name)
	return call.Name, entry.Namespace()
}

func (r *registrar) before(ctx context.Context, c rttool.Call, approved *permissions.Action) (hook.Decision, error) {
	for {
		decision, err := r.prepareCall(ctx, c, approved)
		if !errors.Is(err, permissions.ErrPolicyChanged) || ctx.Err() != nil {
			return decision, err
		}
		// A settings change invalidated the connector plan before commit.
		// Re-read the method permissions and rebuild the exact call.
	}
}

func (r *registrar) prepareCall(ctx context.Context, c rttool.Call, approved *permissions.Action) (hook.Decision, error) {
	view := agent.Current(ctx)
	deny := func(reason string) (hook.Decision, error) {
		return hook.Decision{Verdict: hook.Deny, Reason: rttool.ErrorResult(reason)}, nil
	}
	if !r.Allowed(ctx, c) {
		return deny("tool outside authorized scope")
	}
	entry, _ := r.Registry.LookupEntry(c.Name)
	if entry.Receipt == tooldata.QuickReplies && len(chatdata.OfferedReplies(view.Items)) > 0 {
		return deny("quick replies have already been prepared for this turn")
	}
	ctx = assistantdata.WithTranscript(ctx, view.Items)
	action, needs, err := r.Registry.ApprovalFor(ctx, r.Work, c.Step, c)
	var input rttool.InputError
	if err != nil {
		if message := browsercontract.StartupMessage(err); message != "" {
			return deny(message)
		}
		if errors.As(err, &input) {
			return deny(rttool.ArgumentHint(entry.Spec.Parameters, c.Arguments, input.Error()))
		}
		if action.Category == permissions.Connectors && r.Work.ConnectorFollowup() {
			return deny(ConnectorError(r.Work, err))
		}
		if action.Category == permissions.Connectors || errors.Is(err, permissions.ErrTargetUnavailable) {
			return deny(err.Error())
		}
		return hook.Decision{}, err
	}
	if r.Registry.HasEffect(c) {
		if err = r.Store.Renew(ctx, r.Work, r.Lease); err != nil {
			return hook.Decision{}, &agent.PersistenceError{Cause: err}
		}
	}
	if err = r.Skills.CheckUses(ctx, skillcontext.SkillUses(view.Items)); err != nil {
		return deny("blocked before dispatch because a skill is no longer available")
	}
	if !needs {
		return hook.Decision{Verdict: hook.Next}, nil
	}
	if r.Authorizer == nil {
		return deny("policy unavailable")
	}
	action.Arguments = c.Arguments
	cp := view.Cursor
	cp.InFlight = &agent.InFlightCall{ID: c.ID, Annotations: r.Registry.Annotations(r.Work, c)}
	auth, err := r.Authorizer.PrepareDispatch(ctx, r.Work, action, cp)
	if err != nil {
		return hook.Decision{}, &agent.PersistenceError{Cause: err}
	}
	switch auth.Result {
	case permissions.AskUser:
		return hook.Decision{Verdict: hook.Wait, Ref: c.ID}, nil
	case permissions.Allow:
		if err := r.Skills.CheckUses(ctx, skillcontext.SkillUses(view.Items)); err != nil {
			return deny("tool was not dispatched because a skill is no longer available")
		}
		action.Approval, action.ModelReviewID, action.VoiceCallID = auth.Approval, auth.ModelReviewID, auth.VoiceCallID
		action.AutoApproved, action.FullApproved = auth.AutoApproved, auth.FullApproved
		*approved = action
		return hook.Decision{Verdict: hook.Next}, nil
	default:
		message := approvalBlockMessage(auth.Reason, action.Category)
		if r.Work.ConnectorFollowup() && action.Category == permissions.Connectors && action.ConnectorMode == permissions.Ask {
			message = "该操作需要确认，定时任务无法等待审批。"
		}
		body := rttool.ErrorResult(message)
		if auth.UserReply != "" {
			raw, _ := json.Marshal(map[string]string{"error": message, "user_reply": auth.UserReply})
			body = string(raw)
		}
		if r.Work.ApprovalSubject().Unattended && entry.Receipt == tooldata.PageReceipt {
			target := action.Origin
			if action.ReviewContext != nil && action.ReviewContext.TargetURL != "" {
				target = action.ReviewContext.TargetURL
			}
			raw, _ := json.Marshal(map[string]string{"error": message, "code": auth.Reason, "target": target})
			body = string(raw)
		}
		if entry.Receipt == tooldata.PageReceipt && auth.Approval != nil {
			body = WithApproval(body, auth.Approval)
		}
		return hook.Decision{Verdict: hook.Deny, Reason: body}, nil
	}
}

func (r *registrar) recover(ctx context.Context, c rttool.Call) (rttool.Result, bool, error) {
	c = rttool.Call{ToolCall: c.ToolCall, Step: c.Step}
	result, ok, err := r.Registry.RecoverInterruptedDelegation(ctx, r.Work, c)
	if err == nil && !ok {
		result, ok, err = r.Registry.RecoverInterruptedEffect(ctx, r.Work, c)
	}
	if err != nil {
		return rttool.Result{}, false, err
	}
	entry, declared := r.Registry.LookupEntry(c.Name)
	receipt := rttool.Result{Text: result, Status: string(toolresult.ToolCompleted), Effect: c.Name}
	if declared {
		receipt.Effect = confirmedEffect(entry.Policy, c.Name, result)
	}
	if !ok {
		receipt = rttool.Result{IsError: true, Text: rttool.ErrorResult("the previous execution was interrupted after starting this action; inspect stored state before deciding whether to retry"), Status: string(toolresult.ToolUnknown)}
	}
	if store, ok := r.Store.(interface {
		ConsumedApproval(context.Context, string, string, string) (*permissions.ApprovalFact, error)
	}); ok && entry.Receipt == tooldata.PageReceipt {
		fact, err := store.ConsumedApproval(ctx, r.Work.SessionID, r.Work.ID, fmt.Sprintf("%d:%s", c.Step, c.ID))
		if err != nil {
			return rttool.Result{}, false, &agent.PersistenceError{Cause: err}
		}
		if fact != nil {
			receipt.Text = WithApproval(receipt.Text, fact)
			receipt.Retain = true
		}
	}
	return receipt, true, nil
}

func approvalBlockMessage(reason string, category permissions.Category) string {
	authority := "browser"
	if category == permissions.Instance {
		authority = "instance"
	}
	if category == permissions.Exec {
		authority = "local command"
	}
	if category == permissions.Connectors {
		authority = "connector"
	}
	switch reason {
	case "website_review_denied":
		return "Website review denied this operation or its authorization score was too low. It did not run. Use another permitted source or report the limitation."
	case "website_review_failed":
		return "Website review was unavailable or invalid. No operation ran. Use another permitted source or report the limitation."
	case "background_exec_ask":
		return "当前设置要求每次询问，后台无法确认，命令未执行。"
	case "background_exec_disabled":
		return "本机命令已停用，命令未执行。"
	case "background_exec_unavailable":
		return "后台命令审查失败或超时，命令未执行。"
	case "background_exec_no_request":
		return "找不到创建任务时的用户原话，命令未执行。"
	case "background_exec_uncertain":
		return "无法确认用户授权，后台命令未执行。"
	case "background_exec_denied":
		return "后台命令未获授权，请换一种做法或说明受阻原因。"
	case "user_review_denied":
		return "审查拒绝了这次操作，未执行。尊重用户的拒绝或撤回。用户补充授权后可以重新调用并送审。"
	case "voice_denied":
		return "Not executed. Voice review found a refusal or an operation outside the request. Respect a refusal without retrying the goal. For excess scope only, use a narrower action or clarify."
	case "voice_clarify":
		return "Not executed. The reply did not authorize this operation. Adjust changed parameters and resubmit for review, or resubmit unchanged to ask again if unclear. If the topic changed, let it go."
	case "background_approval_unavailable":
		return "background_approval_unavailable: this source or action requires human permission; background work cannot wait for approval. Use another authorized public source or report blocked without repeating this action"
	case "expired":
		return authority + " approval expired before this action was dispatched"
	case "revoked", "policy_denied":
		return authority + " action is blocked by the current permission policy"
	case "consumed":
		return "this action was already admitted for dispatch; its result is uncertain"
	case "action_changed":
		return "the exact " + authority + " action or its destination changed after approval"
	case "policy_unavailable":
		return authority + " approval is unavailable"
	default:
		return authority + " action was not approved; do not repeat it in this turn"
	}
}
