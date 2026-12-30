package realtime

import (
	"context"
	"encoding/base64"
	"sync/atomic"
	"time"

	contract "github.com/dearsprout/sprout/internal/features/voice/contract"
)

// Pin the same optional 24 kHz speech route as other playback at admission.
func (p RealtimeProvider) WithOpeningSpeech(fn func(context.Context, string) ([]byte, error)) *RealtimeProvider {
	p.synthesize = fn
	return &p
}

// A call-scoped one-shot. Real caller audio takes precedence even before
// upstream VAD has had time to report it. No synthetic user item is sent.
type openingTurn struct {
	stopped  atomic.Bool
	waiting  atomic.Bool
	started  atomic.Bool
	rejected chan struct{}
}

func (o *openingTurn) observe(event providerEvent) {
	if o == nil {
		return
	}
	switch event.Type {
	case "response.created":
		if o.waiting.Load() {
			o.started.Store(true)
		} else {
			o.stopped.Store(true)
		}
	case "response.done":
		if event.Response != nil && event.Response.Status == "failed" {
			o.reject(mediaError{})
		} else {
			o.stopped.Store(true)
		}
	case "input_audio_buffer.speech_started", "input_audio_buffer.committed", "response.output_audio.delta", "response.cancel":
		o.stopped.Store(true)
	}
}

func (o *openingTurn) reject(e mediaError) bool {
	if o == nil || o.stopped.Load() || e.EventID != "" && e.EventID != "sprout-opening" || !o.waiting.CompareAndSwap(true, false) {
		return false
	}
	o.rejected <- struct{}{}
	return true
}

func (o *openingTurn) run(ctx context.Context, link activeMedia, frames *clientFrames, observer *transcriptObserver, p *RealtimeProvider) mediaOutcome {
	select {
	case <-ctx.Done():
		return mediaOutcome{}
	case <-time.After(350 * time.Millisecond):
	}
	if o.stopped.Load() {
		return mediaOutcome{}
	}
	o.waiting.Store(true)
	if err := link.send(ctx, clientFrame{Type: "response.create", EventID: "sprout-opening"}); err != nil {
		return mediaOutcome{contract.Failed, "provider_disconnected"}
	}
	select {
	case <-ctx.Done():
		return mediaOutcome{}
	case <-o.rejected:
	case <-time.After(5 * time.Second):
		if o.started.Load() {
			o.waiting.Store(false)
			return mediaOutcome{}
		}
	}
	o.waiting.Store(false)
	if o.stopped.Load() {
		return mediaOutcome{}
	}
	// Some endpoints reject an empty first turn. Use the configured playback
	// provider on the existing media socket, keeping microphone forwarding live.
	textOnly := func() mediaOutcome {
		// Preserve the live duplex channel even when speech is unavailable.
		if observer.bridge != nil && !o.stopped.Load() && ctx.Err() == nil {
			if err := observer.bridge.Observe(ctx, observer.call, contract.Event{ID: "host:opening", Type: "opening.text"}); err != nil && ctx.Err() == nil {
				return mediaOutcome{contract.Failed, "transcript_unavailable"}
			}
		}
		return mediaOutcome{}
	}
	if p.synthesize == nil {
		return textOnly()
	}
	text := observer.call.Opening.Content
	longOpening := len([]rune(text)) > 400
	if longOpening {
		text = observer.call.Opening.Reason
	}
	speech, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	pcm, err := p.synthesize(speech, text)
	if ctx.Err() != nil || o.stopped.Load() {
		return mediaOutcome{}
	}
	if err != nil || len(pcm) == 0 || len(pcm)%2 != 0 {
		return textOnly()
	}
	const id = "sprout-opening"
	zero := 0
	if frames.send(ctx, providerEvent{Type: "response.created", Response: &providerResponse{ID: id, Status: "in_progress"}}) != nil {
		return mediaOutcome{contract.Ended, "client_disconnected"}
	}
	// Pace fallback playback. A caller who starts speaking can stop it immediately.
	for len(pcm) > 0 {
		if o.stopped.Load() {
			_ = frames.send(ctx, providerEvent{Type: "response.done", Response: &providerResponse{ID: id, Status: "cancelled"}})
			return mediaOutcome{}
		}
		n := min(len(pcm), SampleRate/5)
		frame := providerEvent{Type: "response.output_audio.delta", ResponseID: id, ItemID: id, OutputIndex: &zero, ContentIndex: &zero, Delta: base64.StdEncoding.EncodeToString(pcm[:n])}
		if frames.send(ctx, frame) != nil {
			return mediaOutcome{contract.Ended, "client_disconnected"}
		}
		pcm = pcm[n:]
		if len(pcm) > 0 {
			select {
			case <-ctx.Done():
				return mediaOutcome{}
			case <-time.After(100 * time.Millisecond):
			}
		}
	}
	if err := observer.provider(ctx, providerEvent{Type: "response.output_audio_transcript.done", ResponseID: id, Transcript: text}); err != nil {
		return mediaOutcome{contract.Failed, "transcript_unavailable"}
	}
	_ = frames.send(ctx, providerEvent{Type: "response.done", Response: &providerResponse{ID: id, Status: "completed"}})
	if longOpening {
		return textOnly()
	}
	return mediaOutcome{}
}
