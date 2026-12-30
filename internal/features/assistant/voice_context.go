package assistant

import (
	"context"
	"errors"
	"time"

	promptdata "github.com/dearsprout/sprout/internal/features/prompts/contract"
	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/agent/observation"
)

// SummarizeVoiceHistory uses the summary role and the caller's captured prompt bundle.
func (r *Runtime) SummarizeVoiceHistory(ctx context.Context, text string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, r.summaryTimeout(25*time.Second))
	defer cancel()
	reply, err := r.observe(ctx, "voice-summary", observation.Task{Prompt: promptdata.Resolve(ctx, "voice/history-summary"), Input: []runagent.Item{runagent.Text("user", text).WithQuoted(true)}})
	if err != nil {
		return "", err
	}
	if len(reply.Message.Calls()) != 0 || len(reply.Message.Text()) > 32000 {
		return "", errors.New("invalid voice history summary")
	}
	return reply.Message.Text(), nil
}
