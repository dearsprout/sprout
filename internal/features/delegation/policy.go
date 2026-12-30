// Package delegation defines product roles and context inheritance for the
// generic multiagent coordinator. Policy callbacks are pure and transaction-safe.
package delegation

import (
	delegationdata "github.com/dearsprout/sprout/internal/features/delegation/contract"

	workdata "github.com/dearsprout/sprout/internal/features/work/contract"

	"encoding/json"

	recorderr "github.com/dearsprout/sprout/internal/shared/record"

	"github.com/dearsprout/sprout/internal/features/web"

	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/tool"
)

type Policy struct{}

func (Policy) Child(w workdata.Work) bool          { return w.Kind == workdata.KindSubagent }
func (Policy) DirectChildren(w workdata.Work) bool { return w.CanCoordinate() }
func (Policy) Owns(parent, child workdata.Work) bool {
	if parent.SessionID != child.SessionID || child.Kind != workdata.KindSubagent {
		return false
	}
	if parent.CanCoordinate() {
		return child.DelegationRecipientID == parent.ID && child.DelegationDepth == 2
	}
	return child.DelegationDepth == 1
}
func (Policy) Prepare(parent workdata.Work, input workdata.Submission, previous *workdata.Work) (workdata.Submission, error) {
	if input.Kind != workdata.KindSubagent || input.Scheduled || input.DelegationContinuation || input.ScheduledPublicResearch ||
		input.SessionID != parent.SessionID || input.ParentID == "" || input.ID == "" {
		return workdata.Submission{}, recorderr.ErrInvalid
	}
	switch input.DelegationRole {
	case "", workdata.DelegationPublicResearch, workdata.DelegationAppBuilder:
		if input.BrowserWindowID != "" {
			return workdata.Submission{}, recorderr.ErrInvalid
		}
	case workdata.DelegationBrowser:
	default:
		return workdata.Submission{}, recorderr.ErrInvalid
	}
	switch {
	case parent.Kind == workdata.KindChat && !parent.Scheduled && !parent.DelegationContinuation:
		input.DelegationDepth = 1
	case parent.CanCoordinate() && input.DelegationRole == "":
		input.DelegationDepth = 2
	default:
		return workdata.Submission{}, recorderr.ErrInvalid
	}
	if input.ParentID != parent.ID {
		if previous == nil || previous.ID != input.ParentID || previous.SessionID != parent.SessionID || previous.Kind != workdata.KindSubagent ||
			previous.DelegationDepth != input.DelegationDepth ||
			(input.DelegationDepth == 2 && previous.DelegationRecipientID != parent.ID) ||
			previous.DelegationRole != input.DelegationRole {
			return workdata.Submission{}, recorderr.ErrNotFound
		}
	}
	messages, sources, err := inherited(parent, true)
	if err != nil {
		return workdata.Submission{}, err
	}
	if previous != nil && (input.DelegationRole == "" || input.DelegationRole == workdata.DelegationAppBuilder) {
		input.DelegationTaskID, input.PreviousRunID = previous.TaskID(), previous.ID
		// The initiating turn owns the new activity, cancellation and delivery.
		input.ParentID = parent.ID
	}
	input.DelegationRecipientID = parent.ID
	input.InheritedContext = ""
	raw, err := json.Marshal(sources)
	if err != nil {
		return workdata.Submission{}, err
	}
	input.InheritedSources = string(raw)
	if input.DelegationDepth == 1 && input.DelegationRole == "" {
		raw, err := json.Marshal(messages)
		if err != nil {
			return workdata.Submission{}, err
		}
		input.InheritedContext = string(raw)
	}
	return input, nil
}
func (p Policy) SendAllowed(parent, child workdata.Work) error {
	if !p.Owns(parent, child) {
		return recorderr.ErrNotFound
	}
	switch child.DelegationRole {
	case "", workdata.DelegationAppBuilder:
		return nil
	case workdata.DelegationBrowser:
		return tool.InputError("请用 browser.manage_windows 查找窗口 ID，再用 " + delegationdata.BrowserBrowse + " 继续浏览任务。")
	case workdata.DelegationPublicResearch:
		return tool.InputError("公开研究不支持追加。需要重新派发时请用 " + delegationdata.WebResearch + "，不要并行重派同一目标。")
	default:
		return recorderr.ErrInvalid
	}
}
func (p Policy) InputAllowed(parent, child workdata.Work) error {
	if (child.DelegationRole != "" && child.DelegationRole != workdata.DelegationAppBuilder) || child.BackgroundSilent || child.Scheduled || (!parent.CanCoordinate() && !parent.InteractiveChat()) {
		return recorderr.ErrNotFound
	}
	return p.SendAllowed(parent, child)
}
func (p Policy) Input(parent, child workdata.Work) ([]string, error) {
	if err := p.InputAllowed(parent, child); err != nil {
		return nil, err
	}
	_, sources, err := inherited(parent, false)
	return sources, err
}
func (p Policy) InputPolicy() delegationdata.InputPolicy {
	return delegationdata.InputPolicy{Authorize: p.InputAllowed, Prepare: p.Input}
}
func BrowserInputPolicy() delegationdata.InputPolicy {
	return delegationdata.InputPolicy{Authorize: CheckBrowserOwner, Prepare: BrowserInput}
}
func (Policy) Wait(parent workdata.Work, cp runagent.Checkpoint) (int64, error) {
	if !parent.CanCoordinate() || !cp.Completed || cp.Inference.Active || len(cp.Pending) != 0 {
		return 0, recorderr.ErrInvalid
	}
	return cp.Offsets["1"], nil
}
func BrowserInput(parent, child workdata.Work) ([]string, error) {
	if !BrowserOwner(parent, child) {
		return nil, recorderr.ErrNotFound
	}
	_, sources, err := inherited(parent, false)
	return sources, err
}
func BrowserOwner(parent, child workdata.Work) bool {
	return parent.SessionID == child.SessionID && parent.Kind == workdata.KindChat && !parent.Scheduled && !parent.DelegationContinuation && child.Kind == workdata.KindSubagent && child.DelegationRole == workdata.DelegationBrowser && !child.BackgroundSilent && !child.Scheduled && child.DelegationDepth == 1
}
func inherited(parent workdata.Work, paired bool) ([]runagent.Item, []string, error) {
	messages := []runagent.Item{runagent.Text("user", parent.Text)}
	if parent.Resume != nil {
		messages = parent.Resume.Items
		if paired {
			messages = InheritableMessages(messages)
		}
	}
	var sources []string
	if parent.InheritedSources != "" {
		if err := json.Unmarshal([]byte(parent.InheritedSources), &sources); err != nil {
			return nil, nil, err
		}
	}
	sources = append(sources, web.ObservedURLs(messages, parent.DelegationRecipientID == "")...)
	return messages, sources, nil
}

func CheckBrowserOwner(parent, child workdata.Work) error {
	if !BrowserOwner(parent, child) {
		return recorderr.ErrNotFound
	}
	return nil
}
