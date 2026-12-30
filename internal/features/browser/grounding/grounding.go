// Package grounding owns visual target interpretation, not browser input.
package grounding

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"time"

	browser "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
	promptdata "github.com/dearsprout/sprout/internal/features/prompts/contract"
	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/agent/observation"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
	"github.com/dearsprout/sprout/internal/shared/media"
)

type Model func(context.Context, observation.Task) (llm.Response, error)

func Bind(client Model, modelID string) browser.Grounder {
	return func(ctx context.Context, img media.ModelImage, description string) (browser.Grounding, error) {
		if client == nil {
			return browser.Grounding{}, browser.ErrUnsupported
		}
		ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
		defer cancel()
		reply, err := client(ctx, observation.Task{Model: modelID, Prompt: promptdata.Resolve(ctx, "browser/visual-grounding"), Input: []runagent.Item{
			runagent.Assistant("", []rttool.Call{rttool.Call{ToolCall: llm.ToolCall{Arguments: "{}", ID: "visual_frame", Name: "browser.observe"}}}...),
			runagent.ToolResult("visual_frame", 0, "", "目标描述："+description, []media.ModelImage{img}...),
		}})
		if err != nil {
			return browser.Grounding{}, err
		}
		if len(reply.Message.Calls()) > 0 {
			return browser.Grounding{}, browser.ErrUnsupported
		}
		return Parse(reply.Message.Text())
	}
}
func Parse(text string) (browser.Grounding, error) {
	var raw struct {
		Status string `json:"status"`
		X      *int   `json:"x"`
		Y      *int   `json:"y"`
		Reason string `json:"reason"`
	}
	dec := json.NewDecoder(strings.NewReader(text))
	dec.DisallowUnknownFields()
	if len(text) > 4096 || dec.Decode(&raw) != nil {
		return browser.Grounding{}, browser.ErrUnsupported
	}
	var extra any
	if !errors.Is(dec.Decode(&extra), io.EOF) {
		return browser.Grounding{}, browser.ErrUnsupported
	}
	r := browser.Grounding{Status: raw.Status, Reason: raw.Reason}
	switch raw.Status {
	case "ok":
		if raw.X == nil || raw.Y == nil || *raw.X < 0 || *raw.X > 1000 || *raw.Y < 0 || *raw.Y > 1000 {
			return r, browser.ErrUnsupported
		}
		r.X, r.Y = *raw.X, *raw.Y
	case "not_visible", "ambiguous", "unsupported":
		if raw.X != nil || raw.Y != nil {
			return r, browser.ErrUnsupported
		}
	default:
		return r, browser.ErrUnsupported
	}
	return r, nil
}
