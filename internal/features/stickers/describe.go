package stickers

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	prompts "github.com/dearsprout/sprout/internal/features/prompts/contract"
	data "github.com/dearsprout/sprout/internal/features/stickers/contract"
	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/agent/observation"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/shared/media"
	"github.com/dearsprout/sprout/internal/shared/quota"
	"github.com/dearsprout/sprout/internal/shared/record"
)

func (s *Service) describe(ctx context.Context, b []byte) (string, string, error) {
	if s.observe == nil {
		return "", "", record.ErrNotFound
	}
	img, _, err := media.PrepareModelImage(b)
	if err != nil {
		return "", "", err
	}
	item := agent.Text("user", "<image/>")
	item.Images = []media.ModelImage{img}
	const limit = 35 * time.Second
	limited, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	raw, err := s.observe(limited, true, observation.Task{Thinking: llm.ThinkingDisabled, Prompt: prompts.Resolve(ctx, "stickers/describe"), Input: []agent.Item{item}, Timeout: limit})
	if err != nil {
		return "", "", err
	}
	var result struct{ Title, Description string }
	start, end := strings.IndexByte(raw, '{'), strings.LastIndexByte(raw, '}')
	if start < 0 || end <= start || json.Unmarshal([]byte(raw[start:end+1]), &result) != nil || validate(data.StickerChange{Title: &result.Title, Description: &result.Description}) != nil {
		return "", "", record.ErrInvalid
	}
	return result.Title, result.Description, nil
}

type Capture func(context.Context) (context.Context, error)

// One worker belongs to the current daemon generation. The pending flag is
// durable, so cancellation or a crash leaves the same item eligible on restart.
func (s *Service) Run(ctx context.Context, capture Capture) {
	for ctx.Err() == nil {
		if s.pass(ctx, capture) {
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-s.wake:
		case <-time.After(10 * time.Second):
		}
	}
}

func (s *Service) pass(parent context.Context, capture Capture) bool {
	v, err := s.store.NextSticker(parent)
	if err != nil {
		return false
	}
	ctx, cancel := quota.Interruptible(parent)
	defer cancel()
	bound, err := capture(ctx)
	var title, description string
	if err == nil {
		var raw []byte
		raw, err = s.preview(v)
		if err == nil {
			title, description, err = s.describe(bound, raw)
		}
	}
	if ctx.Err() != nil || errors.Is(err, quota.ErrPaused) || quota.IsExhausted(err) {
		return false
	}
	var next time.Time
	if err != nil && v.Attempts < 2 {
		next = time.Now().Add([]time.Duration{10 * time.Second, time.Minute}[v.Attempts])
	}
	return s.store.DescribeSticker(parent, v, title, description, next) == nil
}
