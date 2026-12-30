package material

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/dearsprout/sprout/internal/runtime/job/progress"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/shared/telemetry"
)

const (
	progressInterval = 30 * time.Second
	// NoDataWarning is diagnostic only. Keep the role's absolute deadline
	// and the runner's existing recovery policy, including for silent models.
	NoDataWarning = 90 * time.Second
)

// Measure logical input, excluding transport framing and base64 expansion.
func inputBytes(r llm.Request) int {
	var parts func([]llm.Part) int
	parts = func(ps []llm.Part) int {
		n := 0
		for _, p := range ps {
			n += len(p.Text) + len(p.Signature)
			if p.Image != nil {
				n += len(p.Image.Data)
			}
			if c := p.ToolCall; c != nil {
				n += len(c.Name) + len(c.Arguments)
			}
			if p.ToolResult != nil {
				n += parts(p.ToolResult.Content)
			}
		}
		return n
	}
	n := len(r.System)
	for _, m := range r.Messages {
		n += parts(m.Parts)
	}
	for _, t := range r.Tools {
		n += len(t.Name) + len(t.Description) + len(t.Parameters)
	}
	return n
}

func observeProvider(ctx context.Context, r llm.Request, scope *progress.Scope) (context.Context, func()) {
	step := scope.Provider()
	log := telemetry.Logger(ctx)
	start := time.Now()
	log.InfoContext(ctx, "provider inference started", "input_bytes", inputBytes(r), "model_call", step.Number, "duration_ms", 0, "output_chars", 0)
	var first sync.Once
	report := func(p llm.StreamProgress) {
		first.Do(func() {
			ms := time.Since(start).Milliseconds()
			log.InfoContext(ctx, "provider first response", "latency_ms", ms, "duration_ms", ms, "thinking_chars", p.ThinkingChars, "output_chars", p.OutputChars)
		})
		kind := ""
		switch {
		case p.Arguments:
			kind = progress.Arguments
		case p.ThinkingChars > 0:
			kind = progress.Thinking
		case p.OutputChars > 0:
			kind = progress.Output
		}
		scope.Data(kind, p.Tool, p.ThinkingChars, p.OutputChars)
	}
	ticker := time.NewTicker(progressInterval)
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-stop:
				return
			case <-ticker.C:
				v := scope.Tick()
				now := time.Now()
				last := v.LastData
				if last.IsZero() {
					last = start
				}
				idle := now.Sub(last)
				level := slog.LevelInfo
				if idle >= NoDataWarning {
					level = slog.LevelWarn
				}
				log.Log(ctx, level, "provider inference progress", "kind", v.Kind, "tool", v.Tool, "phase", v.Phase, "duration_ms", now.Sub(start).Milliseconds(), "idle_ms", idle.Milliseconds(), "received", !v.LastData.IsZero(), "thinking_chars", v.Thinking, "output_chars", v.Output)
			}
		}
	}()
	return llm.WithProgress(ctx, report), func() { close(stop); <-done }
}
