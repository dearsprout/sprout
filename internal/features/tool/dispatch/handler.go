package dispatch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	browsercontract "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
	connectorcontract "github.com/dearsprout/sprout/internal/capabilities/connector"
	execcontract "github.com/dearsprout/sprout/internal/capabilities/sandbox/exec"
	workspacefs "github.com/dearsprout/sprout/internal/capabilities/sandbox/files"
	"github.com/dearsprout/sprout/internal/features/browser"
	connectorsdata "github.com/dearsprout/sprout/internal/features/connectors/contract"
	processdata "github.com/dearsprout/sprout/internal/features/process/contract"
	assistantdata "github.com/dearsprout/sprout/internal/features/roles/contract"
	tooldata "github.com/dearsprout/sprout/internal/features/tool/contract"
	"github.com/dearsprout/sprout/internal/features/tool/discovery"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/agent"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
	permissions "github.com/dearsprout/sprout/internal/security/review/permission"
	"github.com/dearsprout/sprout/internal/shared/media"
	"github.com/dearsprout/sprout/internal/shared/toolresult"
)

func (r *Dispatcher) Annotations(w workdata.Work, c rttool.Call) rttool.Annotations {
	e, _ := r.LookupEntry(c.Name)
	if w.BoundConnectorReads() && e.Binding == tooldata.ConnectorBinding {
		// A background read still needs its own serial approval and quota check.
		// ReadOnly would batch calls that share the same authorization slot.
		return rttool.Annotations{Idempotent: true}
	}
	if r.IndependentRead(w, c) {
		return rttool.Annotations{ReadOnly: true}
	}
	if e.Mode == tooldata.Change || e.Resolve != nil || e.Approval != nil {
		return rttool.Annotations{Destructive: true}
	}
	return rttool.Annotations{Idempotent: true}
}

func (r *Dispatcher) Handler(name string, w workdata.Work, auth *permissions.Action, check func(context.Context, map[string]string) error, uses func([]agent.Item) map[string]string) rttool.Handler {
	entry, found := r.LookupEntry(name)
	return func(ctx context.Context, a rttool.Action) (rttool.Result, error) {
		if !found || a.Name != name {
			return rttool.Result{Text: rttool.ErrorResult("tool is unavailable for this work item"), IsError: true, Status: string(toolresult.ToolNotDispatched)}, nil
		}
		items := agent.Current(ctx).Items
		if err := check(ctx, uses(items)); err != nil {
			return rttool.Result{Text: rttool.ErrorResult("tool was not dispatched because a skill is no longer available"), IsError: true, Status: string(toolresult.ToolNotDispatched)}, nil
		}
		call := rttool.Call{ToolCall: a.ToolCall, Step: a.Step}
		v := Execute(entry, assistantdata.WithTranscript(ctx, items), w, call, *auth)
		scheduledRead := w.BoundConnectorReads() && entry.Binding == tooldata.ConnectorBinding
		if scheduledRead && len(v.Content) > rttool.DefaultResultLimit {
			v = dispatchError("connector response too large for a complete read", false)
		}
		effect := !scheduledRead && r.HasEffect(call)
		if effect && errors.Is(ctx.Err(), context.DeadlineExceeded) && v.Outcome == toolresult.ToolFailed {
			v.Outcome = toolresult.ToolUnknown
		}
		trusted := v.Outcome == toolresult.ToolCompleted && entry.Receipt == tooldata.TrustedReceipt
		result := rttool.Result{Text: v.Content, Images: v.Images, Status: string(v.Outcome), IsError: v.Outcome != toolresult.ToolCompleted, Trusted: trusted, Retain: trusted || entry.Receipt == tooldata.QuickReplies}
		result.Quoted = entry.Quoted || w.BoundConnectorReads()
		if scheduledRead && !result.IsError {
			result.Retain = true
			result.EvidenceDigest = connectorsdata.ReadDigest(w.SessionID, w.ID, call, auth.Digest, v.Content)
		}
		if effect && v.Outcome == toolresult.ToolCompleted {
			result.Effect = confirmedEffect(entry.Policy, call.Name, v.Content)
		}
		if entry.Receipt == tooldata.PageReceipt && auth.Key == fmt.Sprintf("%d:%s", call.Step, call.ID) && auth.Name == call.Name {
			result.Text = WithApproval(result.Text, auth.Approval)
			result.Retain = result.Retain || auth.Approval != nil
		}
		return result, nil
	}
}

func confirmedEffect(policy tooldata.Policy, name, body string) string {
	if policy.Receipt == tooldata.PageReceipt || policy.Receipt == tooldata.BrowserSummary {
		return browser.ConfirmedEffect(name, body)
	}
	return name + " " + body
}

// WithApproval reserves the top-level field for the host. An empty array
// scopes the absence of a human decision to this dispatch, not the whole run.
func WithApproval(body string, fact *permissions.ApprovalFact) string {
	facts := []permissions.ApprovalFact{}
	if fact != nil {
		facts = append(facts, *fact)
	}
	var result map[string]json.RawMessage
	if json.Unmarshal([]byte(body), &result) != nil || result == nil {
		if fact == nil {
			return body
		}
		value, _ := json.Marshal(body)
		result = map[string]json.RawMessage{"result": value}
	}
	result["approvalFacts"], _ = json.Marshal(facts)
	raw, _ := json.Marshal(result)
	return string(raw)
}

func (r *Dispatcher) ApprovalFor(ctx context.Context, work workdata.Work, round int, call rttool.Call) (permissions.Action, bool, error) {
	e, ok := r.LookupEntry(call.Name)
	if !ok || !Available(e, work) {
		return permissions.Action{}, false, nil
	}
	e, args, err := resolveCallEntry(e, call)
	if err != nil {
		return permissions.Action{}, false, nil // Execute uses the same validator.
	}
	if e.Bind != nil {
		args, err = e.Bind(ctx, work, args)
		if err != nil {
			return permissions.Action{}, false, err
		}
	}
	if !Available(e, work) {
		return permissions.Action{}, false, rttool.InputError("tool operation unavailable")
	}
	if e.Approval == nil {
		return permissions.Action{}, false, nil
	}
	action, err := e.Approval(ctx, work, call, args)
	action.Key = fmt.Sprintf("%d:%s", round, call.ID)
	return action, true, err
}

func Execute(e assistantdata.Entry, ctx context.Context, work workdata.Work, call rttool.Call, action permissions.Action) assistantdata.Result {
	if !Available(e, work) {
		return assistantdata.Result{Content: rttool.ErrorResult("tool is unavailable for this work item"), Outcome: toolresult.ToolNotDispatched}
	}
	parameters := e.Spec.Parameters
	e, args, err := resolveCallEntry(e, call)
	if err != nil {
		return assistantdata.Result{Content: rttool.ErrorResult(rttool.ArgumentHint(parameters, call.Arguments, safeError(err))), Outcome: toolresult.ToolNotDispatched}
	}
	if e.Bind != nil {
		args, err = e.Bind(ctx, work, args)
		if err != nil {
			return assistantdata.Result{Content: rttool.ErrorResult(safeError(err)), Outcome: toolresult.ToolNotDispatched}
		}
	}
	if !Available(e, work) {
		return assistantdata.Result{Content: rttool.ErrorResult("tool operation unavailable"), Outcome: toolresult.ToolNotDispatched}
	}
	if e.Approval != nil {
		bound := action.Name == call.Name && action.Origin != ""
		if e.UIOnly {
			key := fmt.Sprintf("%d:%s", call.Step, call.ID)
			bound = bound && action.Category == permissions.Instance && action.ScreenOnly && action.Key == key && action.Arguments == call.Arguments && action.Approval != nil && action.Approval.ID != "" && action.Approval.Action == call.Name && action.Approval.Decision == permissions.AllowOnce && action.ModelReviewID == "" && !action.AutoApproved && !action.FullApproved && action.Digest == action.InstanceDigest(work.SessionID, work.ID, key, call.Arguments)
		} else if e.Binding == tooldata.SetupBinding {
			key := fmt.Sprintf("%d:%s", call.Step, call.ID)
			human := action.Approval != nil && action.Approval.ID != "" && action.Approval.Action == call.Name && action.Approval.Decision == permissions.AllowOnce
			bound = bound && action.Setup() && work.SetupText() && !action.ScreenOnly && !action.AutoApproved && action.VoiceCallID == "" && action.Origin == "local" && action.ScopeID == call.Name && action.Key == key && action.Arguments == call.Arguments && action.Digest == action.InstanceDigest(work.SessionID, work.ID, key, call.Arguments) && (human || action.ModelReviewID != "" || action.FullApproved)
		} else if e.Binding == tooldata.WatcherBinding {
			key := fmt.Sprintf("%d:%s", call.Step, call.ID)
			human := action.Approval != nil && action.Approval.ID != "" && action.Approval.Action == call.Name && action.Approval.Decision == permissions.AllowOnce
			bound = bound && action.WatcherReview() && work.InteractiveChat() && !action.AutoApproved && action.Key == key && action.Arguments == call.Arguments && action.Digest == action.WatcherDigest(work.SessionID, work.ID, key) && (human || action.ModelReviewID != "" || action.FullApproved)
		} else if e.Binding == tooldata.CommandBinding {
			human := action.Approval != nil && action.Approval.Action == call.Name && action.Approval.Decision == permissions.AllowOnce
			reviewed := (action.ModelReviewID != "" || (action.FullApproved || action.AutoApproved && action.ExecReview.Automatic) && (action.VoiceCallID == "" || action.VoiceCallID == work.VoiceCallID)) && processdata.MatchesExecReview(call, action.Summary, action.ExecReview)
			bound = bound && action.Category == permissions.Exec && action.Key == fmt.Sprintf("%d:%s", call.Step, call.ID) &&
				action.Arguments == call.Arguments && (human || reviewed) && work.CanExecuteCommand() && (!work.BackgroundCommand() || !human && !action.FullApproved && action.VoiceCallID == "")
		} else if e.Binding == tooldata.ConnectorBinding {
			bound = bound && action.Category == permissions.Connectors && action.ScopeID != ""
			if work.BoundConnectorReads() {
				bound = bound && action.BackgroundConnectorRead && action.ConnectorMode == permissions.Allow &&
					action.Key == fmt.Sprintf("%d:%s", call.Step, call.ID) && action.Arguments == call.Arguments &&
					action.Origin == args.Text("connector_id") && action.Digest != [32]byte{}
			}
		} else {
			bound = bound && action.WindowID != ""
		}
		if !bound {
			return assistantdata.Result{Content: rttool.ErrorResult("this tool requires authorization"), Outcome: toolresult.ToolNotDispatched}
		}
	}
	result, err := e.Handle(ctx, assistantdata.Invocation{Work: work, Call: call, Authorization: action}, args)
	if err != nil {
		message := safeError(err)
		if e.Binding == tooldata.ConnectorBinding {
			message = ConnectorError(work, err)
		}
		var input rttool.InputError
		if errors.As(err, &input) {
			message = rttool.ArgumentHint(parameters, call.Arguments, message)
		}
		return dispatchError(message, errors.Is(err, browsercontract.ErrOutcomeUnknown) || errors.Is(err, connectorcontract.ErrInvocationUnknown) || errors.Is(err, workspacefs.ErrOutcomeUnknown) || errors.Is(err, execcontract.ErrOutcomeUnknown))
	}
	envelope, err := json.Marshal(result)
	var images []media.ModelImage
	outcome := toolresult.ToolCompleted
	if rich, ok := result.(assistantdata.ImageResult); ok {
		envelope, err = []byte(rich.Text), nil
		images = rich.Images
		if rich.Outcome != "" {
			outcome = rich.Outcome
		}
	}
	if loaded, ok := result.(discovery.Load); ok {
		envelope, err = loaded.Text()
	}
	if text, ok := result.(assistantdata.TextResult); ok {
		envelope = []byte(text)
		err = nil
	}
	if err != nil || len(envelope) > 512<<10 {
		return dispatchError("could not return the complete tool result", e.Mode == tooldata.Change)
	}
	return assistantdata.Result{Content: string(envelope), Outcome: outcome, Images: images}
}

func dispatchError(message string, uncertain bool) assistantdata.Result {
	result := assistantdata.Result{Content: rttool.ErrorResult(message), Outcome: toolresult.ToolFailed}
	if uncertain {
		result.Outcome = toolresult.ToolUnknown
	}
	return result
}
