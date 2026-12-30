package roles

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	"github.com/dearsprout/sprout/internal/features/delegation"
	multiagent "github.com/dearsprout/sprout/internal/features/delegation/coordinator"
	promptdata "github.com/dearsprout/sprout/internal/features/prompts/contract"
	assistantdata "github.com/dearsprout/sprout/internal/features/roles/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/hook"
	rendered "github.com/dearsprout/sprout/internal/runtime/prompt"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func delegatedHistory(ctx context.Context, r *assistantdata.Role, child workdata.Work) ([]runagent.Item, error) {
	parent, err := r.Store.WorkByID(ctx, child.SessionID, child.DelegationRecipientID)
	if err != nil {
		return nil, fmt.Errorf("load the initiating conversation turn: %w", err)
	}
	if child.DelegationDepth == 2 {
		if !parent.CanCoordinate() {
			return nil, recorderr.ErrInvalid
		}
		// The coordinator supplies context in the leaf assignment.
		return nil, nil
	}
	if child.BackgroundSilent && child.DelegationRole == workdata.DelegationBrowser && parent.KindPolicy().FeedProduction && child.ParentID == parent.ID {
		return nil, nil
	}
	if parent.Kind != workdata.KindChat || parent.DelegationContinuation {
		return nil, recorderr.ErrInvalid
	}
	if child.DelegationRole != "" {
		return nil, nil
	}
	var history []runagent.Item
	if child.InheritedContext == "" || json.Unmarshal([]byte(child.InheritedContext), &history) != nil {
		return nil, fmt.Errorf("delegated context snapshot missing or invalid")
	}
	return history, nil
}

func assignment(ctx context.Context, r *assistantdata.Role) error {
	w := r.Work
	profile, _ := r.Persona(ctx)
	r.Static(r.SystemPrompt(ctx, w, nil, time.Time{}, profile))
	if w.PreviousRunID != "" {
		r.Static(promptdata.Resolve(ctx, "delegation/resume"))
	}
	if w.Resume != nil {
		return nil
	}
	if w.DelegationRecipientID != "" {
		history, err := delegatedHistory(ctx, r, w)
		if err != nil {
			return err
		}
		r.Input.History = history
	}
	if w.PreviousRunID != "" {
		prior, err := workdata.ResumeContext(ctx, r.Store, w, nil)
		if err != nil {
			return err
		}
		r.Input.History = append(r.Input.History, prior)
	} else if w.DelegationRole == workdata.DelegationBrowser && w.ParentID != "" {
		parent, err := r.Store.WorkByID(ctx, w.SessionID, w.ParentID)
		if err != nil && !errors.Is(err, recorderr.ErrNotFound) {
			return err
		}
		if parent.Kind == workdata.KindSubagent && parent.Result != "" {
			r.Input.History = append(r.Input.History, workdata.ConversationHistory([]chatdata.Message{{Role: "user", Text: parent.Text}, {Role: "assistant", Text: parent.Result}})...)
		}
	}
	text := w.Text
	if w.BrowserWindowID != "" {
		data, _ := json.Marshal(map[string]string{"task_id": w.BrowserWindowID})
		text += "\n\n" + string(data)
	}
	if w.BrowserContext != "" {
		text += "\n\n" + w.BrowserContext
	}
	// Keep the assignment itself separate from quoted profile data. Browser
	// and public-research specialists receive only their restricted briefs.
	if w.DelegationRole == "" {
		if style := r.StylePreferences(ctx); style != "" {
			data, _ := json.Marshal(map[string]string{"style_preferences": style})
			item := runagent.Text("user", string(data)).WithQuoted(true)
			item.Retain = true
			r.Input.Input = append(r.Input.Input, item)
		}
	}
	r.Input.Input = append(r.Input.Input, runagent.Text("user", text))
	return nil
}
func Child(ctx context.Context, r *assistantdata.Role) error {
	if err := assignment(ctx, r); err != nil {
		return err
	}
	w := r.Work
	if w.DelegationRole == "" && w.DelegationRecipientID != "" {
		r.Static(promptdata.Resolve(ctx, "delegation/child"))
	}
	if w.CanCoordinate() {
		r.Static(promptdata.Resolve(ctx, "delegation/coordinator"))
	}
	if err := r.Explore(ctx, w.DelegationRole == ""); err != nil {
		return err
	}
	if _, ok := r.Store.(multiagent.JoinStore); ok && w.CanCoordinate() {
		coord := multiagent.Coordinator{Store: r.Store, Policy: delegation.Policy{}}
		if w.Resume != nil && w.Resume.Records["join"] != nil {
			r.Plain(ctx)
			r.Agent.Dynamic = nil
			r.Agent.Sources = append(r.Agent.Sources, joinInbox{coord, w})
			r.Agent.Output = nil
		} else {
			r.OnStop(func(ctx context.Context, e hook.Payload) (hook.Decision, error) {
				parked, err := coord.Park(ctx, w, runagent.Current(ctx).Cursor)
				if parked {
					return hook.Decision{Verdict: hook.Wait, Reason: "subagent", Ref: w.ID}, nil
				}
				return hook.Decision{}, err
			})
		}
	}
	r.OnStop(func(ctx context.Context, e hook.Payload) (hook.Decision, error) {
		return hook.Decision{}, r.Store.Finish(ctx, w, e.Text, "")
	})
	return nil
}

type joinInbox struct {
	coordinator multiagent.Coordinator
	work        workdata.Work
}

func (j joinInbox) Since(ctx context.Context, id string, after int64) ([]runagent.Item, int64, error) {
	if after != 0 {
		return nil, after, nil
	}
	results, err := j.coordinator.Join(ctx, j.work)
	if err != nil {
		return nil, after, err
	}
	handoff, err := DelegationHandoff(j.work.Text, results)
	const key = "delegation/coordinator-synthesis"
	instruction := runagent.Item{Source: "system", Retain: true, Guidance: []rendered.Block{{ID: key, Body: promptdata.Resolve(ctx, key)}}}
	return []runagent.Item{instruction, runagent.Text("user", handoff).WithQuoted(true)}, 1, err
}
