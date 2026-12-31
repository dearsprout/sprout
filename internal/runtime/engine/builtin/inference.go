package builtin

import (
	"context"
	"errors"
	"strings"

	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/job/progress"
	"github.com/dearsprout/sprout/internal/runtime/llm"
)

// An attempt is private until every output reviewer has accepted the entire response.
// Only exact public text is eligible for chunk replay. A provider can coalesce or
// rewrite deltas, in which case only the reviewed result may leave the boundary.
func infer(ctx context.Context, a *agent.Agent, client llm.Provider, req llm.Request, attempt int, sink agent.EventSink) (llm.Response, []agent.Event, error) {
	var buffer []agent.Event
	var text strings.Builder
	var stream llm.StreamSink
	if sink != nil {
		stream = func(e llm.StreamEvent) error {
			if e.Kind != llm.TextDelta && e.Kind != llm.ItemCompleted {
				return nil
			}
			if text.Len()+len(e.Text) > 16<<20 || len(buffer) >= 1<<18 {
				return agent.ErrBudget
			}
			if e.Kind == llm.TextDelta {
				text.WriteString(e.Text)
			} else {
				e.Text = ""
			}
			buffer = append(buffer, agent.Event{Kind: agent.EventKind(e.Kind), ItemID: e.ItemID, Text: e.Text})
			return nil
		}
	}
	res, err := client.Complete(ctx, req, stream)
	if err != nil {
		return llm.Response{}, nil, err
	}
	if err := a.CheckOutput(ctx, res.Message, attempt); err != nil {
		return llm.Response{}, nil, err
	}
	public := body(res.Message)
	if public == "" {
		return res, nil, nil
	}
	if len(buffer) == 0 || text.String() != public {
		buffer = []agent.Event{{Kind: agent.TextDelta, Text: public}}
	}
	return res, buffer, nil
}

type inference struct {
	Withhold func(llm.Message) bool
	Request  llm.Request
	Client   llm.Provider
	Input    []agent.Item
	Options  stepOptions
	Notice   func() string
}

func (p inference) complete(ctx context.Context, a *agent.Agent, id string, step int, sink agent.EventSink) (llm.Response, error) {

	begin := func() *progress.Scope {
		return progress.Begin(ctx, progress.Step{Kind: progress.InputReview, Role: a.ID})
	}
	reviewScope := begin()
	defer func() {
		if reviewScope != nil {
			reviewScope.End()
		}
	}()
	if err := a.CheckInput(ctx, p.Input); err != nil {
		return llm.Response{}, err
	}
	if p.Client == nil {
		return llm.Response{}, errors.New("missing inference provider")
	}
	if p.Options.Timeout <= 0 {
		p.Options.Timeout = a.Model.Timeout
	}
	ctx = progress.WithAttempt(ctx, progress.Attempt{Role: a.ID, Step: step})
	attempt := 0
	return runStep(ctx, p.Options, func(ctx context.Context) (llm.Response, error) {
		attempt++
		if reviewScope == nil {
			reviewScope = begin()
		}
		ctx = progress.WithReview(ctx, reviewScope)
		defer func() { reviewScope.End(); reviewScope = nil }()
		attemptID := progress.Inference(ctx).ID
		send := func(event agent.Event) error {
			if sink == nil {
				return nil
			}
			event.RunID = id
			event.AttemptID = attemptID
			event.Attempt = attempt
			event.Step = step
			if event.ItemID == "" && (event.Kind == agent.TextDelta || event.Kind == agent.ItemCompleted) {
				event.ItemID = attemptID
			}
			if err := sink(event); err != nil {
				return &agent.StreamError{Cause: err}
			}
			return nil
		}
		if err := send(agent.Event{Kind: agent.InferenceStarted}); err != nil {
			return llm.Response{}, err
		}
		req := p.Request
		if p.Notice != nil {
			req.System += p.Notice()
		}
		result, events, err := infer(ctx, a, p.Client, req, attempt, sink)
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		if err == nil && (p.Withhold == nil || !p.Withhold(result.Message)) {
			for _, e := range events {
				if err = send(e); err != nil {
					break
				}
			}
		}
		if end := send(agent.Event{Kind: agent.InferenceComplete}); end != nil {
			return llm.Response{}, end
		}
		return result, err
	})
}
