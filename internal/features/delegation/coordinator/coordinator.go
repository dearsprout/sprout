package coordinator

import (
	"context"
	"errors"

	delegationdata "github.com/dearsprout/sprout/internal/features/delegation/contract"
	tooldata "github.com/dearsprout/sprout/internal/features/tool/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

type Coordinator struct {
	Display     func(string) tooldata.Display
	Store       Reader
	Policy      Policy
	SelectModel func(context.Context, string) (string, error)
}

func (c Coordinator) Spawn(ctx context.Context, parent workdata.Work, input workdata.Submission) (workdata.Work, error) {
	store, ok := c.Store.(Submitter)
	if !ok || c.Policy == nil {
		return workdata.Work{}, recorderr.ErrNotFound
	}
	if err := ctx.Err(); err != nil {
		return workdata.Work{}, err
	}
	if c.SelectModel != nil {
		model, err := c.SelectModel(ctx, input.Model)
		if err != nil {
			return workdata.Work{}, err
		}
		input.Model, input.DefaultedModel = model, true
	}
	return store.SubmitDelegatedWork(ctx, parent, input, func(saved workdata.Work, previous *workdata.Work) (workdata.Submission, error) {
		result, err := c.Policy.Prepare(saved, input, previous)
		if err != nil {
			return workdata.Submission{}, err
		}
		if result.ID != input.ID || result.ParentID != input.ParentID || result.ScopeID() != saved.ScopeID() {
			return workdata.Submission{}, recorderr.ErrInvalid
		}
		return result, nil
	})
}
func (c Coordinator) Find(ctx context.Context, scope, id string) (workdata.Work, error) {
	if c.Store == nil || c.Policy == nil {
		return workdata.Work{}, recorderr.ErrNotFound
	}
	child, err := c.Store.WorkByID(ctx, scope, id)
	if err != nil {
		return workdata.Work{}, err
	}
	if child.ScopeID() != scope || !c.Policy.Child(child) {
		return workdata.Work{}, recorderr.ErrNotFound
	}
	return child, nil
}
func (c Coordinator) CheckOwner(parent, child workdata.Work) error {
	if c.Policy == nil || parent.ScopeID() != child.ScopeID() || !c.Policy.Owns(parent, child) {
		return recorderr.ErrNotFound
	}
	return nil
}
func (c Coordinator) Owned(ctx context.Context, caller workdata.Work, id string) (workdata.Work, error) {
	child, err := c.Find(ctx, caller.ScopeID(), id)
	if err != nil {
		return workdata.Work{}, err
	}
	return child, c.CheckOwner(caller, child)
}
func (c Coordinator) Send(ctx context.Context, parent workdata.Work, id, requestID, text string) (workdata.Work, error) {
	store, ok := c.Store.(InputStore)
	if !ok || c.Policy == nil {
		return workdata.Work{}, recorderr.ErrNotFound
	}
	return store.SendDelegatedInput(ctx, parent, id, requestID, text, delegationdata.InputPolicy{
		Authorize: func(p, ch workdata.Work) error {
			if err := c.Policy.SendAllowed(p, ch); err != nil {
				return err
			}
			return c.Policy.InputAllowed(p, ch)
		}, Prepare: c.Policy.Input,
		Resume: func(saved workdata.Work, previous *workdata.Work) (workdata.Submission, error) {
			input := workdata.Submission{ID: requestID, SessionID: saved.SessionID, Kind: workdata.KindSubagent, ParentID: previous.ID, DelegationRole: previous.DelegationRole, DelegationTitle: previous.DelegationTitle, Text: text}
			if previous.DelegationRole == "" {
				input.Model = saved.Model
				if c.SelectModel != nil {
					model, err := c.SelectModel(ctx, input.Model)
					if err != nil {
						return workdata.Submission{}, err
					}
					input.Model, input.DefaultedModel = model, true
				}
			}
			return c.Policy.Prepare(saved, input, previous)
		},
	})
}

type SendReceipt struct {
	ID       string `json:"id"`
	Accepted bool   `json:"accepted"`
	Appended bool   `json:"appended"`
	Resumed  bool   `json:"resumed"`
	Message  string `json:"message"`
}

func Receipt(child workdata.Work, effect string) SendReceipt {
	resumed := child.ID == effect
	message := "已追加到运行中的任务"
	if resumed {
		message = "已恢复原任务"
	}
	return SendReceipt{ID: child.TaskID(), Accepted: true, Appended: !resumed, Resumed: resumed, Message: message}
}

func (c Coordinator) Close(ctx context.Context, parent workdata.Work, id string) error {
	if _, err := c.Owned(ctx, parent, id); err != nil {
		return err
	}
	store, ok := c.Store.(Canceller)
	if !ok {
		return recorderr.ErrNotFound
	}
	return store.CancelDelegatedWork(ctx, parent, id, c.CheckOwner)
}
func (c Coordinator) Park(ctx context.Context, work workdata.Work, checkpoint runagent.Checkpoint) (bool, error) {
	store, ok := c.Store.(JoinStore)
	if !ok || c.Policy == nil {
		return false, recorderr.ErrNotFound
	}
	if _, err := c.Policy.Wait(work, checkpoint); err != nil {
		return false, err
	}
	return store.ParkDelegation(ctx, work, checkpoint, c.Policy.Wait)
}
func (c Coordinator) Join(ctx context.Context, work workdata.Work) ([]workdata.Work, error) {
	if c.Policy == nil || !c.Policy.DirectChildren(work) {
		return nil, recorderr.ErrInvalid
	}
	store, ok := c.Store.(JoinStore)
	if !ok {
		return nil, recorderr.ErrNotFound
	}
	children, err := store.DelegatedChildren(ctx, work)
	if err != nil {
		return nil, err
	}
	for _, child := range children {
		if !Settled(child.State) {
			return nil, recorderr.ErrConflict
		}
	}
	return children, nil
}
func Settled(status string) bool {
	return status == "completed" || status == "failed" || status == "cancelled"
}

// Recover reads a committed effect; it never selects a model or resubmits work.
func (c Coordinator) Recover(ctx context.Context, parent workdata.Work, id, previousID, title, text string, appendInput bool) (workdata.Work, bool, error) {
	if appendInput {
		store, ok := c.Store.(InputStore)
		if !ok || c.Policy == nil {
			return workdata.Work{}, false, recorderr.ErrNotFound
		}
		return store.RecoverDelegatedInput(ctx, parent, id, previousID, text, c.Policy.InputAllowed)
	}
	child, err := c.Find(ctx, parent.ScopeID(), id)
	if errors.Is(err, recorderr.ErrNotFound) {
		return workdata.Work{}, false, nil
	}
	if err != nil {
		return workdata.Work{}, false, err
	}
	if child.ParentID != previousID || child.DelegationTitle != title || child.Text != text || child.DelegationRole != "" ||
		child.DelegationRecipientID != parent.ID {
		return workdata.Work{}, false, nil
	}
	child.Result, child.Error = "", ""
	return child, true, nil
}
