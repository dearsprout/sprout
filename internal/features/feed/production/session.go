package production

import (
	"context"
	"encoding/json"
	"errors"
	"slices"

	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
	retry "github.com/dearsprout/sprout/internal/runtime/agent/retry"
	"github.com/dearsprout/sprout/internal/runtime/job"
	"github.com/dearsprout/sprout/internal/runtime/tool"
)

// Session runs successive stages in the same agent conversation. One owner
// calls it serially. Each stage keeps its own journal; completed earlier stages
// are replayed from receipts, never rerun when a later stage fails.
type Session struct {
	ID, Role   string
	Production Production
}
type sessionState struct {
	Role   string   `json:"role"`
	Stages []string `json:"stages"`
	Latest string   `json:"latest"`
	// Freeze the result before later stages edit the same file. An exhausted
	// cursor stays incomplete: the host, not the model, advanced this stage.
	Retained map[string]json.RawMessage `json:"retained,omitempty"`
}

func exhausted(err error) bool {
	var persistence *runagent.PersistenceError
	if errors.As(err, &persistence) || errors.Is(err, runagent.ErrReview) || errors.Is(err, job.ErrLease) ||
		errors.Is(err, ErrUncertain) || errors.Is(err, ErrContract) || errors.Is(err, context.Canceled) {
		return false
	}
	var rejected *CompletionError
	var retries *retry.RetryExhausted
	var timeout interface{ Timeout() bool }
	return errors.Is(err, ErrBudget) || errors.As(err, &rejected) || errors.As(err, &retries) ||
		errors.As(err, &timeout) && timeout.Timeout()
}

func (s Session) Run(ctx context.Context, d Definition) (json.RawMessage, error) {
	if s.ID == "" || s.Role == "" || s.Production.Records == nil {
		return nil, ErrContract
	}
	key := "session/" + s.ID
	state := sessionState{Role: s.Role}
	raw, err := s.Production.Records.Load(ctx, key)
	if err != nil {
		return nil, err
	}
	if len(raw) > 0 && (json.Unmarshal(raw, &state) != nil || state.Role != s.Role) {
		return nil, ErrContract
	}
	d.ID = key + "/" + d.ID
	d.Role = s.Role
	if d.SeatLimit > 0 {
		remaining := d.SeatLimit - d.Reserve
		for _, stage := range state.Stages {
			if stage == d.ID {
				break
			}
			cp, _, ok, err := s.Production.Log.Load(ctx, s.Production.runID(stage))
			if err != nil {
				return nil, err
			}
			if !ok || !cp.Completed && state.Retained[stage] == nil {
				return nil, ErrContract
			}
			if !(s.Role == "correspondent" && stage == key+"/research") {
				remaining -= cp.Attempts
			}
		}
		if remaining <= 0 {
			return nil, ErrBudget
		}
		d.MaxAttempts = min(d.MaxAttempts, remaining)
	}
	if result := state.Retained[d.ID]; result != nil {
		cp, _, ok, e := s.Production.Log.Load(ctx, s.Production.runID(d.ID))
		if e != nil {
			return nil, e
		}
		if !ok || d.Retain == nil || cp.Contract != definitionKey(d) {
			return nil, ErrContract
		}
		return result, nil
	}
	replay := slices.Contains(state.Stages, d.ID)
	if state.Latest != "" && !replay {
		d.SeedHistory, err = s.history(ctx, state)
		if err != nil {
			return nil, err
		}
	}
	result, err := s.Production.Run(ctx, d)
	if replay {
		return result, err
	}
	if err != nil {
		if ctx.Err() != nil || d.Retain == nil || !exhausted(err) {
			return nil, err
		}
		var loadErr error
		result, loadErr = d.Retain(ctx)
		if loadErr != nil {
			return nil, loadErr
		}
		if len(result) == 0 {
			return nil, err
		}
		if state.Retained == nil {
			state.Retained = make(map[string]json.RawMessage)
		}
		state.Retained[d.ID] = result
	}
	state.Stages = append(state.Stages, d.ID)
	state.Latest = s.Production.runID(d.ID)
	raw, err = json.Marshal(state)
	if err != nil {
		return nil, err
	}
	if err = s.Production.Records.Save(ctx, key, raw); err != nil {
		return nil, err
	}
	return result, nil
}

func (s Session) history(ctx context.Context, state sessionState) ([]runagent.Item, error) {
	cp, items, ok, err := s.Production.Log.Load(ctx, state.Latest)
	if err != nil {
		return nil, err
	}
	if !ok || len(state.Stages) == 0 {
		return nil, ErrContract
	}
	history := runagent.View(items)
	if cp.Completed {
		return history, nil
	}
	result := state.Retained[state.Stages[len(state.Stages)-1]]
	if result == nil {
		return nil, ErrContract
	}
	// A tool budget can expire mid-batch. Never seed an unpaired call.
	if len(cp.Pending) > 0 {
		found := false
		for i, v := range slices.Backward(history) {
			if v.ToolRound == cp.PendingStep && slices.ContainsFunc(v.Calls(), func(c tool.Call) bool { return c.ID == cp.Pending[0].ID }) {
				history, found = history[:i], true
				break
			}
		}
		if !found {
			return nil, ErrContract
		}
	}
	raw, err := json.Marshal(map[string]json.RawMessage{"retained_document": result})
	if err != nil {
		return nil, err
	}
	return append(history, runagent.Text("user", string(raw))), nil
}
