package titles

import (
	"context"
	"log/slog"
	"time"

	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	promptdata "github.com/dearsprout/sprout/internal/features/prompts/contract"
	stickerdata "github.com/dearsprout/sprout/internal/features/stickers/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/agent/observation"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/shared/telemetry"
)

type sideChatTitleStore interface {
	SideChatNeedsTitle(context.Context, workdata.Work) (bool, error)
	GiveSideChatModelTitle(context.Context, workdata.Work, string) error
}

func Generate(parent context.Context, work workdata.Work, source any, timeout func(time.Duration) time.Duration, restore func(context.Context, workdata.Work) (context.Context, error), observe func(context.Context, string, observation.Task) (llm.Response, error)) {
	store, ok := source.(sideChatTitleStore)
	if !ok || work.Kind != workdata.KindChat || work.Scheduled || work.DelegationContinuation {
		return
	}
	ctx, cancel := context.WithTimeout(parent, timeout(5*time.Second))
	defer cancel()
	pending, err := store.SideChatNeedsTitle(ctx, work)
	if err != nil || !pending {
		return
	}
	ctx, err = restore(ctx, work)
	if err != nil {
		return
	}
	text := work.Text
	if work.StickerID != "" {
		if reader, ok := source.(interface {
			WorkMessageCards(context.Context, workdata.Work) ([]chatdata.Card, error)
		}); ok {
			refs, e := reader.WorkMessageCards(ctx, work)
			if e != nil {
				return
			}
			text = stickerdata.PlainText(stickerdata.UserBody(text, work.StickerID), refs)
		}
	}
	count := 0
	for offset := range text {
		if count == 2048 {
			text = text[:offset]
			break
		}
		count++
	}
	result, err := observe(ctx, "title", observation.Task{Model: work.Model, Prompt: promptdata.Resolve(ctx, "session/title"), Input: []runagent.Item{runagent.Text("user", text)}})
	if err != nil {
		return
	}
	if err := store.GiveSideChatModelTitle(ctx, work, result.Message.Text()); err != nil && ctx.Err() == nil {
		slog.WarnContext(ctx, "could not save the side chat title", "session_id", work.SessionID, telemetry.Failure(err))
	}
}
