package realtime

import (
	"context"
	"errors"
	"time"
)

const echoTimeout = 700 * time.Millisecond

// Only the client loop appends PCM and releases it to the wire. The ASR
// worker reads an immutable prefix and never touches the wire resampler.
type echoProbe struct {
	ctx    context.Context
	cancel context.CancelFunc
	frames []clientFrame
	window echoWindow
	result chan recognition
}

type recognition struct {
	text string
	err  error
}

func (t *turnControl) listen(ctx context.Context) mediaOutcome {
	for {
		select {
		case <-ctx.Done():
			return mediaOutcome{}
		case p := <-t.jobs:
			if p.ctx.Err() != nil {
				continue
			}
			var resampler omniResampler
			pcm := make([]byte, 0, 2*omniInputRate*p.window.duration/time.Second)
			for _, f := range p.frames {
				pcm = resampler.pcm(pcm, f.Audio)
			}
			text, err := t.provider.transcribe(p.ctx, pcm)
			p.result <- recognition{text, err}
		}
	}
}

func (t *turnControl) resetBuffer() {
	if p := t.probe; p != nil {
		p.cancel()
		t.probe = nil
	}
	t.audio = speechAudio{}
	t.buffered = nil
}

func (t *turnControl) buffer(ctx context.Context, f clientFrame) ([]clientFrame, mediaOutcome) {
	id := t.speaker()
	if id == "" {
		t.resetBuffer()
		return []clientFrame{f}, mediaOutcome{}
	}
	if t.probe != nil {
		// Preserve silence too. The upstream VAD must see the actual gap.
		t.buffered = append(t.buffered, f)
		if len(t.buffered) >= 256 {
			return t.release(ctx, id, t.probe.window, "", "unavailable")
		}
		return nil, mediaOutcome{}
	}
	if len(t.buffered) == 0 {
		// A caller can begin before the first output audio, while the
		// provider is generating. Such speech cannot be a playback echo.
		t.overlap = t.output.samples > 0
	}
	ready := t.audio.add(f, t.provider.bargeIn)
	if t.audio.samples == 0 {
		t.resetBuffer()
		return []clientFrame{f}, mediaOutcome{}
	}
	t.buffered = append(t.buffered, f)
	if !ready {
		if len(t.buffered) >= 256 {
			// Tiny frames must never cause an early interrupt.
			t.resetBuffer()
		}
		return nil, mediaOutcome{}
	}
	w := t.output.window(time.Now(), sampleDuration(t.audio.samples))
	if !t.overlap {
		w.text = nil
	} else if t.jobs != nil && len(t.buffered) < 256 {
		check, cancel := context.WithTimeout(ctx, echoTimeout)
		p := &echoProbe{ctx: check, cancel: cancel, frames: t.buffered, window: w, result: make(chan recognition, 1)}
		select {
		case t.jobs <- p:
			t.probe = p
			return nil, mediaOutcome{}
		default: // A cancelled provider call hasn't drained yet.
			cancel()
		}
	}
	return t.release(ctx, id, w, "", "unavailable")
}

func (t *turnControl) pendingProbe() *echoProbe {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.probe
}

func (t *turnControl) finishProbe(ctx context.Context, p *echoProbe, r recognition) ([]clientFrame, mediaOutcome) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if ctx.Err() != nil || t.probe != p {
		return nil, mediaOutcome{}
	}
	failure := ""
	if p.ctx.Err() == context.DeadlineExceeded || errors.Is(r.err, context.DeadlineExceeded) {
		failure = "timeout"
	} else if r.err != nil {
		failure = "unavailable"
	}
	w := p.window
	if len(w.text) < 3 {
		// A transcript can follow its audio. Keep the original capture time.
		w = t.output.window(w.started, w.duration)
	}
	return t.release(ctx, t.speaker(), w, r.text, failure)
}

func (t *turnControl) release(ctx context.Context, id string, w echoWindow, text, failure string) ([]clientFrame, mediaOutcome) {
	batch, p := t.buffered, t.probe
	t.resetBuffer()
	if !t.judge(w, text, failure) {
		if len(w.text) > 0 {
			t.sentWindow = &w
		}
		return batch, t.interrupt(ctx, id)
	}
	// The decision applies only to the captured prefix. A real interruption
	// may have begun while the ASR was in flight, even without a silent gap.
	var out []clientFrame
	for _, f := range batch[len(p.frames):] {
		next, result := t.buffer(ctx, f)
		if result.reason != "" {
			return nil, result
		}
		out = append(out, next...)
	}
	return out, mediaOutcome{}
}
