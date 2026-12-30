// Package llmtest supplies deterministic providers without network access.
package llmtest

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"sync"
)

type Reply struct {
	// FromRequest fills dynamic references such as run-specific file paths.
	// The script still consumes exactly one reply per request.
	FromRequest func(llm.Request) llm.Response
	Response    llm.Response
	Events      []llm.StreamEvent
	Err         error
}
type Script struct {
	mu       sync.Mutex
	Replies  []Reply
	Requests []llm.Request
}

func (s *Script) Complete(ctx context.Context, q llm.Request, sink llm.StreamSink) (llm.Response, error) {
	s.mu.Lock()
	s.Requests = append(s.Requests, q)
	if len(s.Replies) == 0 {
		s.mu.Unlock()
		return llm.Response{}, errors.New("script exhausted")
	}
	r := s.Replies[0]
	s.Replies = s.Replies[1:]
	s.mu.Unlock()
	for _, e := range r.Events {
		if err := ctx.Err(); err != nil {
			return llm.Response{}, err
		}
		if sink != nil {
			if err := sink(e); err != nil {
				return llm.Response{}, err
			}
		}
	}
	if r.FromRequest != nil {
		return r.FromRequest(q), r.Err
	}
	return r.Response, r.Err
}

type Frame struct {
	Digest   [32]byte
	Response llm.Response
}
type providerFunc func(context.Context, llm.Request, llm.StreamSink) (llm.Response, error)

func (f providerFunc) Complete(ctx context.Context, q llm.Request, s llm.StreamSink) (llm.Response, error) {
	return f(ctx, q, s)
}
func digest(q llm.Request) ([32]byte, error) { raw, e := json.Marshal(q); return sha256.Sum256(raw), e }

// Record retains a request hash and sanitized response only. The caller explicitly
// selects reusable fixture text; raw output and private provider data never leave here.
func Record(p llm.Provider, redact func(string) string, save func(Frame) error) llm.Provider {
	return providerFunc(func(ctx context.Context, q llm.Request, s llm.StreamSink) (llm.Response, error) {
		if err := ctx.Err(); err != nil {
			return llm.Response{}, err
		}
		h, err := digest(q)
		if err != nil {
			return llm.Response{}, err
		}
		if p == nil || save == nil || redact == nil {
			return llm.Response{}, errors.New("recording requires provider, redaction and storage")
		}
		r, err := p.Complete(ctx, q, s)
		if err != nil {
			return r, err
		}
		copy := r
		copy.RequestID = ""
		copy.Message.Parts = nil
		for _, part := range r.Message.Parts {
			switch part.Type {
			case "text":
				copy.Message.Parts = append(copy.Message.Parts, llm.Part{Type: "text", Text: redact(part.Text)})
			case "tool_call":
				if part.ToolCall == nil {
					return r, errors.New("missing tool call")
				}
				t := *part.ToolCall
				t.Arguments = redact(t.Arguments)
				if !json.Valid([]byte(t.Arguments)) {
					return r, errors.New("redaction broke tool arguments")
				}
				copy.Message.Parts = append(copy.Message.Parts, llm.Part{Type: "tool_call", ToolCall: &t})
			}
		}
		return r, save(Frame{h, copy})
	})
}
func Replay(frames []Frame) llm.Provider {
	var mu sync.Mutex
	return providerFunc(func(ctx context.Context, q llm.Request, s llm.StreamSink) (llm.Response, error) {
		if err := ctx.Err(); err != nil {
			return llm.Response{}, err
		}
		h, err := digest(q)
		if err != nil {
			return llm.Response{}, err
		}
		mu.Lock()
		if len(frames) == 0 || frames[0].Digest != h {
			mu.Unlock()
			return llm.Response{}, errors.New("recording mismatch")
		}
		r := frames[0].Response
		frames = frames[1:]
		mu.Unlock()
		if s != nil {
			for _, p := range r.Message.Parts {
				// Rebuild events only from sanitized complete parts. Redacting
				// individual deltas could leak a value split across chunks.
				var event llm.StreamEvent
				switch p.Type {
				case "text":
					event = llm.StreamEvent{Kind: "text_delta", Text: p.Text}
				case "tool_call":
					if p.ToolCall == nil {
						return llm.Response{}, errors.New("invalid recorded call")
					}
					event = llm.StreamEvent{Kind: "tool_call_started", ItemID: p.ToolCall.ID, Name: p.ToolCall.Name}
				default:
					continue
				}
				if err := s(event); err != nil {
					return llm.Response{}, err
				}
			}
		}
		return r, ctx.Err()
	})
}
