package realtime

import (
	"context"
	"strings"
	"sync"
	"time"
	"unicode"

	contract "github.com/dearsprout/sprout/internal/features/voice/contract"
)

// A speech start is tentative. In particular, server_vad reports the stop
// *after* its silence window, which can be longer than the barge-in threshold.
type speechCandidate struct {
	item, response    string
	deadline          time.Time
	stopped, rejected bool
	committed         *providerEvent
	audio             speechAudio
	window            echoWindow
	partial           string
}

type speechAudio struct {
	samples, gap int
	seen         bool
}

// Count the span of speech through short phoneme gaps, never trailing silence.
func (s *speechAudio) add(f clientFrame, threshold time.Duration) bool {
	s.seen = true
	if !f.audible {
		s.gap += f.samples
		if s.gap >= SampleRate*120/1000 {
			s.samples = 0
		}
		return false
	}
	if s.samples > 0 {
		s.samples += s.gap
	}
	s.samples += f.samples
	s.gap = 0
	return s.samples >= int(threshold*time.Duration(SampleRate)/time.Second)
}

// One controller per media socket. Serialize input, upstream transitions and
// deadlines so a late timer can never cancel the next response.
type turnControl struct {
	mu                        sync.Mutex
	provider                  *RealtimeProvider
	observer                  *transcriptObserver
	sendUp                    func(context.Context, clientFrame) error
	sendDown                  func(context.Context, any) error
	wake                      chan struct{}
	active, last, interrupted string
	playing                   bool
	output                    playbackTrack
	jobs                      chan *echoProbe
	probe                     *echoProbe
	echoHistory
	candidate *speechCandidate
	decided   map[string]bool // committed item -> admitted, including late ASR
	buffered  []clientFrame
	audio     speechAudio
	overlap   bool
}

func (t *turnControl) speaker() string {
	id := t.active
	if id == "" && t.playing {
		id = t.last
	}
	if id == t.interrupted {
		return ""
	}
	return id
}

func (t *turnControl) playback(playing bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if playing && !t.playing {
		t.output.start = time.Now()
	}
	if !playing {
		t.resetBuffer()
		t.output = playbackTrack{}
	}
	t.playing = playing
}

func (t *turnControl) clearInput() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.resetBuffer()
	t.sentWindow = nil
}

func (t *turnControl) cancelResponse(ctx context.Context, id string) mediaOutcome {
	cancel := clientFrame{Type: "response.cancel"}
	if !t.provider.usesQwenAudioWire() {
		cancel.ResponseID = id
	}
	if t.sendUp(ctx, cancel) != nil {
		return mediaOutcome{contract.Failed, "provider_disconnected"}
	}
	return mediaOutcome{}
}

func (t *turnControl) interrupt(ctx context.Context, id string) mediaOutcome {
	if id == "" || t.interrupted == id {
		return mediaOutcome{}
	}
	t.interrupted = id
	// A completed response can still have seconds of local audio queued.
	if t.active == id {
		if result := t.cancelResponse(ctx, id); result.reason != "" {
			return result
		}
	}
	event := providerEvent{Type: "sprout.interrupt", ResponseID: id}
	if t.sendDown(ctx, event) != nil {
		return mediaOutcome{contract.Ended, "client_disconnected"}
	}
	if t.observer.provider(ctx, event) != nil {
		return mediaOutcome{contract.Failed, "transcript_unavailable"}
	}
	return mediaOutcome{}
}

func (t *turnControl) microphone(ctx context.Context, f clientFrame) ([]clientFrame, mediaOutcome) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.provider.usesQwenAudioWire() {
		// The upstream VAD notification trails the actual microphone. Keep
		// up to 300 ms of recent speech so network time doesn't eat the onset.
		if c := t.candidate; c != nil {
			if !c.stopped && c.audio.add(f, t.provider.bargeIn) {
				if result := t.confirm(ctx); result.reason != "" {
					return nil, result
				}
			}
		} else if t.speaker() != "" {
			t.audio.add(f, t.provider.bargeIn)
			t.audio.samples = min(t.audio.samples, SampleRate*300/1000)
		} else {
			t.audio = speechAudio{}
		}
		return []clientFrame{f}, mediaOutcome{}
	}
	// Qwen VAD owns both interrupt and reply. Keep tentative samples local:
	// trying to cancel an automatic response after speech_started is too late.
	return t.buffer(ctx, f)
}

func (t *turnControl) schedule(c *speechCandidate, wait time.Duration) {
	c.deadline = time.Now().Add(wait)
	select {
	case t.wake <- struct{}{}:
	default:
	}
}

func (t *turnControl) wait(ctx context.Context) mediaOutcome {
	for ctx.Err() == nil {
		t.mu.Lock()
		var timer <-chan time.Time
		var result mediaOutcome
		if c := t.candidate; c != nil && !c.deadline.IsZero() {
			if d := time.Until(c.deadline); d > 0 {
				timer = time.After(d)
			} else if c.committed != nil {
				result = t.discard(ctx)
			} else {
				c.deadline = time.Time{}
				// On an event-only interval VAD is the available clock. Once PCM
				// arrives its sample clock takes precedence over network jitter.
				if !c.stopped && !c.audio.seen {
					result = t.confirm(ctx)
				}
			}
		}
		t.mu.Unlock()
		if result.reason != "" {
			return result
		}
		select {
		case <-ctx.Done():
		case <-t.wake:
		case <-timer:
		}
	}
	return mediaOutcome{}
}

func (t *turnControl) discard(ctx context.Context) mediaOutcome {
	c := t.candidate
	t.candidate = nil
	if c.item != "" {
		t.decided[c.item] = false
	}
	if c.committed != nil {
		if t.sendUp(ctx, clientFrame{Type: "conversation.item.delete", ItemID: c.item}) != nil {
			return mediaOutcome{contract.Failed, "provider_disconnected"}
		}
	}
	return mediaOutcome{}
}

func (t *turnControl) confirm(ctx context.Context) mediaOutcome {
	c := t.candidate
	t.candidate = nil
	t.remember(c.item, c.window)
	if result := t.interrupt(ctx, c.response); result.reason != "" {
		return result
	}
	if c.committed != nil {
		return t.admit(ctx, *c.committed)
	}
	return mediaOutcome{}
}

func (t *turnControl) admit(ctx context.Context, e providerEvent) mediaOutcome {
	t.decided[e.ItemID] = true
	t.nextReply = e.ItemID
	if t.observer.provider(ctx, e) != nil {
		return mediaOutcome{contract.Failed, "transcript_unavailable"}
	}
	if t.sendDown(ctx, e) != nil {
		return mediaOutcome{contract.Ended, "client_disconnected"}
	}
	if t.sendUp(ctx, clientFrame{Type: "response.create"}) != nil {
		return mediaOutcome{contract.Failed, "provider_disconnected"}
	}
	return mediaOutcome{}
}

func hasWords(s string) bool {
	return strings.ContainsFunc(s, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsNumber(r) })
}

// Return true for events consumed here, before transcript and tool binding.
func (t *turnControl) observe(ctx context.Context, e providerEvent) (bool, mediaOutcome) {
	t.mu.Lock()
	defer t.mu.Unlock()
	switch e.Type {
	case "response.created":
		if e.Response != nil {
			t.active, t.last = e.Response.ID, e.Response.ID
			t.resetBuffer()
			t.output = playbackTrack{}
		}
	case "response.output_audio.delta":
		if e.ResponseID == t.active || e.ResponseID == t.last {
			t.last = e.ResponseID
			if t.output.start.IsZero() {
				t.output.start = time.Now()
			}
			t.output.samples += e.samples
		}
	case "response.output_audio_transcript.delta", "response.output_audio_transcript.done":
		if e.ResponseID == t.last || e.ResponseID == "" && t.active != "" {
			if e.Type == "response.output_audio_transcript.done" {
				if e.Transcript != "" {
					t.output.text = words(e.Transcript)
				}
			} else {
				t.output.text = append(t.output.text, words(e.Delta)...)
			}
		}
	case "response.done":
		if e.Response != nil && t.active == e.Response.ID {
			t.active = ""
			if !t.playing {
				t.resetBuffer()
			}
		}
	}
	if consumed, result := t.checkInput(ctx, e); consumed || t.provider.usesQwenAudioWire() {
		return consumed, result
	}
	c := t.candidate
	matches := c != nil && (e.ItemID == c.item || c.item == "" || e.ItemID == "")
	switch e.Type {
	case "input_audio_buffer.speech_started":
		if c != nil {
			if matches && !c.stopped {
				break
			}
			if result := t.discard(ctx); result.reason != "" {
				return true, result
			}
		}
		if id := t.speaker(); id != "" {
			t.candidate = &speechCandidate{
				response: id, item: e.ItemID, audio: t.audio,
				window: t.output.window(time.Now(), sampleDuration(t.audio.samples)),
			}
			t.audio = speechAudio{}
			t.schedule(t.candidate, t.provider.bargeIn)
		}
	case "input_audio_buffer.speech_stopped":
		if matches && c.committed == nil {
			c.stopped = true
			c.deadline = time.Time{}
		}
	case "input_audio_buffer.cleared":
		if c != nil && c.committed == nil {
			t.candidate = nil
		}
	case "input_audio_buffer.committed":
		if e.ItemID == "" {
			return true, mediaOutcome{contract.Failed, "invalid_provider_frame"}
		}
		if accepted, seen := t.decided[e.ItemID]; seen {
			if !accepted && t.sendUp(ctx, clientFrame{Type: "conversation.item.delete", ItemID: e.ItemID}) != nil {
				return true, mediaOutcome{contract.Failed, "provider_disconnected"}
			}
			return true, mediaOutcome{}
		}
		if !matches {
			return true, t.admit(ctx, e)
		}
		if c.committed != nil {
			return true, mediaOutcome{}
		}
		c.item, c.committed, c.stopped = e.ItemID, &e, true
		if t.provider.inputTranscriptionModel == "" || c.rejected {
			return true, t.discard(ctx)
		}
		t.schedule(c, t.provider.transcriptWait)
		return true, mediaOutcome{}
	case "conversation.item.input_audio_transcription.delta", "conversation.item.input_audio_transcription.completed", "conversation.item.input_audio_transcription.failed":
		delta := e.Type == "conversation.item.input_audio_transcription.delta"
		if accepted, seen := t.decided[e.ItemID]; seen {
			return !accepted || delta, mediaOutcome{}
		}
		if matches && e.ItemID != "" {
			if delta && hasWords(e.Delta) || e.Type == "conversation.item.input_audio_transcription.completed" && hasWords(e.Transcript) {
				c.item = e.ItemID
				text := e.Transcript
				if delta {
					c.partial += e.Delta
					text = c.partial
					// A prefix such as “系” may be followed by “统直接”.
					part := words(text)
					if len(part) < 3 && string(part) != "停" && string(part) != "细说" && strings.Contains(string(c.window.text), string(part)) {
						return true, mediaOutcome{}
					}
				}
				if t.judge(c.window, text, "") {
					return true, t.discard(ctx)
				}
				if !delta {
					c.window = echoWindow{}
				}
				return delta, t.confirm(ctx)
			}
			if !delta {
				c.rejected = true
				if c.committed != nil {
					return true, t.discard(ctx)
				}
			}
			return true, mediaOutcome{}
		}
		return delta, mediaOutcome{}
	}
	return false, mediaOutcome{}
}
