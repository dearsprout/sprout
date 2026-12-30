package realtime

import (
	contract "github.com/dearsprout/sprout/internal/features/voice/contract"

	"context"
	"sync"
	"time"
)

const (
	mediaIdleTimeout = 2 * time.Minute
	mediaBusyHold    = 3 * time.Minute
)

// mediaIdle tracks speech and bounded pauses on one active media stream.
type mediaIdle struct {
	mu           sync.Mutex
	earlier      chan struct{}
	mode         contract.Mode
	silence      time.Duration
	maxBusy      time.Duration
	deadline     time.Time
	busySince    time.Time
	inputPending bool
	toolActive   bool
	callerActive bool
	responseID   string
	finishedID   string
}

func newMediaIdle(now time.Time, mode contract.Mode, silence, maxBusy time.Duration) *mediaIdle {
	return &mediaIdle{
		earlier: make(chan struct{}, 1), mode: mode, silence: silence, maxBusy: maxBusy, deadline: now.Add(silence),
	}
}

func (s *mediaIdle) canCancel(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.responseID != "" && (id == "" || id == s.responseID)
}

func (s *mediaIdle) observe(kind, responseID string, audible bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	previous := s.expiresAt()
	if !now.Before(previous) {
		return
	}
	s.update(now, kind, responseID, audible)
	// A later deadline needs no notification. The waiter can check again
	// at the old deadline. Resume after a short busy interval can be earlier.
	if s.expiresAt().Before(previous) {
		select {
		case s.earlier <- struct{}{}:
		default:
		}
	}
}

func (s *mediaIdle) update(now time.Time, kind, responseID string, audible bool) {
	spoke := false
	switch kind {
	case "tool.started":
		s.toolActive = true
	case "tool.done":
		s.toolActive = false
	case "input_audio_buffer.append":
		if s.mode == contract.ModeManual && audible {
			s.inputPending = true
		}
		spoke = audible && (s.mode == contract.ModeManual || s.callerActive)
	case "input_audio_buffer.speech_started":
		if s.mode == contract.ModeVAD && !s.callerActive {
			s.callerActive, spoke = true, true
		}
	case "input_audio_buffer.commit", "input_audio_buffer.clear":
		s.inputPending = false
	case "input_audio_buffer.speech_stopped", "input_audio_buffer.cleared":
		s.inputPending = false
		s.callerActive = false
	case "response.created":
		if responseID != "" && responseID != s.finishedID {
			s.responseID = responseID
		}
	case "response.done":
		if responseID != "" && responseID == s.responseID {
			s.responseID, s.finishedID = "", responseID
		}
	case "response.output_audio.delta":
		spoke = audible && responseID != s.finishedID && (s.responseID == "" || responseID == s.responseID)
	}

	busy := s.toolActive || s.callerActive || s.responseID != ""
	if busy && s.busySince.IsZero() {
		s.busySince = now
	}
	var paused time.Duration
	if !s.busySince.IsZero() {
		paused = min(now.Sub(s.busySince), s.maxBusy)
	}
	if spoke {
		s.deadline = now.Add(s.silence - paused)
	}
	if !busy && !s.busySince.IsZero() {
		s.deadline = s.deadline.Add(paused)
		s.busySince = time.Time{}
	}
}

// expiresAt projects the end of the current silence allowance. While busy,
// only the capped pause is added to the deadline.
func (s *mediaIdle) expiresAt() time.Time {
	if !s.busySince.IsZero() {
		return s.deadline.Add(s.maxBusy)
	}
	return s.deadline
}

func (s *mediaIdle) wait(ctx context.Context) mediaOutcome {
	timer := time.NewTimer(s.silence)
	defer timer.Stop()
	for ctx.Err() == nil {
		s.mu.Lock()
		delay := time.Until(s.expiresAt())
		s.mu.Unlock()
		if delay <= 0 {
			return mediaOutcome{contract.Ended, "voice_call_idle_timeout"}
		}
		timer.Reset(delay)
		select {
		case <-ctx.Done():
			return mediaOutcome{}
		case <-timer.C:
		case <-s.earlier:
		}
	}
	return mediaOutcome{}
}
