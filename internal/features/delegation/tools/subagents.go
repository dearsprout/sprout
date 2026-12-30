package tools

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/dearsprout/sprout/internal/features/delegation"
	delegationdata "github.com/dearsprout/sprout/internal/features/delegation/contract"
	multiagent "github.com/dearsprout/sprout/internal/features/delegation/coordinator"
	assistantdata "github.com/dearsprout/sprout/internal/features/roles/contract"
	tooldata "github.com/dearsprout/sprout/internal/features/tool/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	"github.com/dearsprout/sprout/internal/shared/toolresult"
)

func (r *Tools) coordinator() multiagent.Coordinator {
	return multiagent.Coordinator{Display: func(n string) tooldata.Display { e, _ := r.Entries.Lookup(n); return e.Display }, Store: r.Conversation, Policy: delegation.Policy{}, SelectModel: r.SubagentModel}
}

func (r *Tools) RegisterAgents() {
	for _, spec := range multiagent.Tools(r.coordinator()) {
		r.Add(spec.Name, spec.Prompt, spec.Policy, spec.Fields, func(ctx context.Context, w assistantdata.Invocation, a rttool.Arguments) (any, error) {
			result, err := spec.Run(ctx, w.Work, w.EffectID(), a)
			if spec.Name == "subagent.send" && err != nil {
				var message string
				switch {
				case errors.Is(err, recorderr.ErrNotFound):
					message = "未执行。当前会话找不到该任务。"
				case errors.Is(err, recorderr.ErrConflict):
					message = "未执行。任务状态或请求已变化，请先查看最新进度。"
				case errors.Is(err, recorderr.ErrInvalid):
					message = strings.TrimPrefix(err.Error(), recorderr.ErrInvalid.Error()+": ")
					if message == recorderr.ErrInvalid.Error() {
						message = "未执行。请核对任务编号和补充内容。"
					}
				}
				if message != "" {
					raw, _ := json.Marshal(multiagent.SendReceipt{Message: message})
					return assistantdata.ImageResult{Text: string(raw), Outcome: toolresult.ToolFailed}, nil
				}
			}
			return result, err
		})
		e := r.Entries.Get(spec.Name)
		if spec.Name == "subagent.spawn" {
			e.Validate = multiagent.TaskArguments
		}
		r.Entries.Set(spec.Name, e)
	}
}

// RecoverInterruptedDelegation only reads work accepted under this exact tool
// effect. It never resubmits a child or resolves a model for a committed write.
func (r *Tools) RecoverInterruptedDelegation(ctx context.Context, work workdata.Work, call rttool.Call) (string, bool, error) {
	if call.Name == "subagent.spawn" || call.Name == "subagent.send" {
		entry := r.Entries.Get(call.Name)
		var args rttool.Arguments
		var err error
		if entry.Validate != nil {
			args, err = entry.Validate(entry.Fields, call)
		} else {
			args, err = rttool.ParseArguments(entry.Fields, call.Arguments)
		}
		if !r.Available(entry, work) || err != nil {
			return "", false, nil
		}
		previous, task := work.ID, args.Text("task")
		if call.Name == "subagent.send" {
			previous, task = args.Text("id"), args.Text("message")
		}
		child, found, err := r.coordinator().Recover(ctx, work, (assistantdata.Invocation{Work: work, Call: call}).EffectID(), previous, strings.TrimSpace(args.Text("title")), task, call.Name == "subagent.send")
		if err != nil || !found {
			return "", found, err
		}
		var receipt any = child
		if call.Name == "subagent.send" {
			receipt = multiagent.Receipt(child, (assistantdata.Invocation{Work: work, Call: call}).EffectID())
		}
		raw, err := json.Marshal(receipt)
		return string(raw), err == nil, err
	}
	var fields []rttool.Field
	switch call.Name {
	case delegationdata.BrowserBrowse, delegationdata.WebResearch:
		if work.Kind != workdata.KindChat || work.Scheduled || work.DelegationContinuation {
			return "", false, nil
		}
		fields = webResearchFields
		if call.Name == delegationdata.BrowserBrowse {
			fields = browserBrowseFields
		}
	default:
		return "", false, nil
	}
	args, err := multiagent.TaskArguments(fields, call)
	if err != nil {
		return "", false, nil
	}
	id := (assistantdata.Invocation{Work: work, Call: call}).EffectID()
	if call.Name == delegationdata.BrowserBrowse && args.Text("task_id") != "new" {
		if store, ok := r.Store.(interface {
			RecoverBrowserInput(context.Context, workdata.Work, string, string, string, delegationdata.Ownership) (workdata.Work, bool, error)
		}); ok {
			child, found, err := store.RecoverBrowserInput(ctx, work, id, args.Text("task_id"), browserInput(args), delegation.CheckBrowserOwner)
			if err != nil || found {
				data, encodeErr := json.Marshal(child)
				return string(data), found, errors.Join(err, encodeErr)
			}
		}
	}
	child, err := r.findChild(ctx, work.SessionID, id)
	if errors.Is(err, recorderr.ErrNotFound) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	parentID, text := work.ID, args.Text("task")
	var role, window, browserContext string
	switch call.Name {
	case delegationdata.BrowserBrowse:
		role = workdata.DelegationBrowser
		browserContext = browserOptions(args)
		if args.Text("task_id") != "new" {
			window = args.Text("task_id")
		}
	case delegationdata.WebResearch:
		role = workdata.DelegationPublicResearch
		text, err = researchMission(args)
		if err != nil {
			return "", false, nil
		}
	}
	if child.ParentID != parentID || child.Text != text || child.DelegationTitle != strings.TrimSpace(args.Text("title")) ||
		child.BrowserContext != browserContext ||
		child.DelegationRole != role || child.BrowserWindowID != window ||
		(child.DelegationRecipientID != "" && child.DelegationRecipientID != work.ID) {
		return "", false, nil
	}
	child.Result, child.Error = "", ""
	receipt, err := json.Marshal(child)
	return string(receipt), err == nil, err
}

func (r *Tools) findChild(ctx context.Context, session, id string) (workdata.Work, error) {
	return r.coordinator().Find(ctx, session, id)
}
