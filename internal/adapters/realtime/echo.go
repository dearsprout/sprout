package realtime

import (
	"log/slog"
	"slices"
	"time"
	"unicode"

	"github.com/mozillazg/go-pinyin"
)

// Audio and text arrive independently and often run ahead of the speaker.
// Keep the playback clock even after response.done until the client drains.
type playbackTrack struct {
	start   time.Time
	samples int
	text    []rune
}

func words(s string) []rune {
	var out []rune
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsNumber(r) {
			out = append(out, unicode.ToLower(r))
		}
	}
	return out
}

type echoWindow struct {
	text     []rune
	started  time.Time
	duration time.Duration
}

func sampleDuration(samples int) time.Duration {
	return time.Duration(samples) * time.Second / SampleRate
}

// Freeze the interval at capture, not at ASR completion. Never extend a
// comparison to the whole turn when the time alignment is unknown.
func (p *playbackTrack) window(end time.Time, duration time.Duration) echoWindow {
	w := echoWindow{started: end, duration: duration}
	sent := sampleDuration(p.samples)
	elapsed := end.Sub(p.start)
	if sent <= 0 || p.start.IsZero() || elapsed < 0 || elapsed > sent+500*time.Millisecond {
		return w
	}
	// During streaming the transcript may lead the audio by several words.
	// Cap the local search even when a full paragraph precedes its first PCM.
	n := len(p.text)
	rate := min(10.0, float64(n)/sent.Seconds())
	pos := int(min(elapsed, sent).Seconds() * rate)
	before := min(16, int(duration.Seconds()*rate)+1)
	lo, hi := max(0, pos-before-3), min(n, pos+4)
	w.text = slices.Clone(p.text[lo:hi])
	return w
}

func (w echoWindow) matches(input []rune) bool {
	n := len(input)
	if n < 3 || n > len(w.text) || string(input) == "等一下" {
		return false
	}
	for i := 0; i+n <= len(w.text); i++ {
		if similarWords(w.text[i:i+n], input) {
			return true
		}
	}
	return false
}

// Three or four characters need an exact or same-tone reading. Allow one
// arbitrary substitution only with at least four other exact characters.
func similarWords(reference, input []rune) bool {
	changed := false
	for i, r := range input {
		if r == reference[i] {
			continue
		}
		if changed || len(input) < 5 && !homophone(r, reference[i]) {
			return false
		}
		changed = true
	}
	return true
}

func homophone(a, b rune) bool {
	args := pinyin.Args{Style: pinyin.Tone}
	x, y := pinyin.SinglePinyin(a, args), pinyin.SinglePinyin(b, args)
	return len(x) > 0 && len(y) > 0 && x[0] == y[0]
}

func (t *turnControl) judge(w echoWindow, text, failure string) bool {
	input := words(text)
	result := failure
	if result == "" {
		switch {
		case len(w.text) == 0 || len(input) == 0:
			result = "unavailable"
		case w.matches(input):
			result = "echo"
		default:
			result = "user"
		}
	}
	slog.Info("voice barge check", "call_id", t.observer.call.CallID, "result", result,
		"duration_ms", elapsedMS(w.started), "chars", len(input), "buffer_ms", w.duration.Milliseconds())
	return result == "echo"
}
