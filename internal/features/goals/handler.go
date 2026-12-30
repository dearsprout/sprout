package goals

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	data "github.com/dearsprout/sprout/internal/features/goals/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/agent/observation"
	retry "github.com/dearsprout/sprout/internal/runtime/agent/retry"
	"github.com/dearsprout/sprout/internal/runtime/job"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

type jobStore interface {
	Finish(context.Context, workdata.Work, string, string) error
}

func RegisterJobs(router *job.Router[workdata.Work], jobs jobStore, maxWorkFailures int, observe func(context.Context, string, observation.Task) (llm.Response, error)) {
	router.Register(data.BookkeepingKind, func(ctx context.Context, w workdata.Work) error {
		store, ok := jobs.(data.BookkeepingStore)
		if !ok || w.Failures >= maxWorkFailures {
			return jobs.Finish(ctx, w, "", "goal bookkeeping unavailable")
		}
		b := Bookkeeper{Store: store, Observe: func(ctx context.Context, prompt string, input any) (json.RawMessage, error) {
			body, err := json.Marshal(input)
			if err != nil {
				return nil, err
			}
			reply, err := observe(ctx, data.BookkeepingKind, observation.Task{Model: w.Model, Prompt: prompt, Input: []agent.Item{agent.Text("user", string(body)).WithQuoted(true)}})
			if err != nil {
				return nil, err
			}
			value := strings.TrimSpace(reply.Message.Text())
			if len(reply.Message.Calls()) != 0 || len(value) > 96000 {
				return nil, nil
			}
			if strings.HasPrefix(value, "```json\n") && strings.HasSuffix(value, "```") {
				value = strings.TrimSpace(value[8 : len(value)-3])
			}
			return json.RawMessage(value), nil
		}}
		err := b.Execute(ctx, w)
		// The session owns provider backoff. Do not spend worker restarts
		// repeating the same unavailable observation.
		var exhausted *retry.RetryExhausted
		if ctx.Err() == nil && (retry.TerminalReason(err) != "" || errors.As(err, &exhausted) && exhausted.Class == retry.RetryProvider) {
			return jobs.Finish(ctx, w, "", "goal bookkeeping unavailable")
		}
		if errors.Is(err, recorderr.ErrConflict) {
			return jobs.Finish(ctx, w, "", "")
		}
		return err
	})
}
