package realtime

import (
	"context"
	"time"

	contract "github.com/dearsprout/sprout/internal/features/voice/contract"
)

// Only inputs that began over playback carry a window. A late final belongs
// to this item and at most its first reply, never to the current speaker.
type echoInput struct {
	window   echoWindow
	response string
}

type echoHistory struct {
	sentWindow *echoWindow
	inputs     map[string]*echoInput
	nextReply  string
	muted      map[string]bool // response ID -> hidden before the client saw created
}

func (t *turnControl) remember(item string, w echoWindow) {
	if len(w.text) == 0 {
		return
	}
	if item == "" {
		t.sentWindow = &w
		return
	}
	if t.inputs == nil {
		t.inputs = make(map[string]*echoInput)
	}
	t.inputs[item] = &echoInput{window: w}
}

func (t *turnControl) bindWindow(item string) {
	if w := t.sentWindow; w != nil && item != "" {
		t.sentWindow = nil
		// An unrecognised batch might never cause a VAD event. Do not
		// attach that stale reference to someone speaking much later.
		if time.Since(w.started) < 5*time.Second {
			t.remember(item, *w)
		}
	}
}

func (t *turnControl) mute(ctx context.Context, id string, hidden bool) mediaOutcome {
	if t.muted == nil {
		t.muted = make(map[string]bool)
	}
	t.muted[id] = hidden
	if hidden {
		// No corresponding response.created was sent to the client.
		t.interrupted = id
		return t.cancelResponse(ctx, id)
	}
	if t.speaker() == id {
		return t.interrupt(ctx, id)
	}
	return mediaOutcome{}
}

// Run before projection, approval matching and tool dispatch. Qwen creates
// replies automatically, so its final ASR can arrive on either side of created.
func (t *turnControl) checkInput(ctx context.Context, e providerEvent) (bool, mediaOutcome) {
	item := e.ItemID
	switch e.Type {
	case "input_audio_buffer.speech_started":
		t.bindWindow(item)
	case "input_audio_buffer.cleared":
		t.sentWindow = nil
	case "input_audio_buffer.committed":
		t.bindWindow(item)
		if t.provider.usesQwenAudioWire() {
			t.nextReply = item
			if accepted, seen := t.decided[item]; seen && !accepted {
				return true, mediaOutcome{}
			}
		}
	case "response.created":
		if e.Response != nil {
			next := t.nextReply
			t.nextReply = ""
			t.sentWindow = nil
			if in := t.inputs[next]; in != nil {
				in.response = e.Response.ID
			}
			if accepted, seen := t.decided[next]; seen && !accepted {
				return true, t.mute(ctx, e.Response.ID, true)
			}
		}
	case "response.done":
		if e.Response != nil {
			if hidden, muted := t.muted[e.Response.ID]; muted {
				// Drain idle and queued function state without dispatching tools.
				e.Response.Status = "cancelled"
				return hidden, mediaOutcome{}
			}
		}
	case "conversation.item.input_audio_transcription.completed", "conversation.item.input_audio_transcription.failed":
		if accepted, seen := t.decided[item]; seen && !accepted {
			return true, mediaOutcome{}
		}
		if in := t.inputs[item]; in != nil {
			delete(t.inputs, item)
			if e.Type != "conversation.item.input_audio_transcription.completed" || !t.judge(in.window, e.Transcript, "") {
				return false, mediaOutcome{}
			}

			committed := t.decided[item]
			t.decided[item] = false
			if !committed && !t.provider.usesQwenAudioWire() {
				// The commit handler deletes this item when it arrives.
				return true, mediaOutcome{}
			}
			if t.observer.provider(ctx, providerEvent{Type: "sprout.echo", ItemID: item}) != nil {
				return true, mediaOutcome{contract.Failed, "transcript_unavailable"}
			}
			if !t.provider.usesQwenAudioWire() && t.sendUp(ctx, clientFrame{Type: "conversation.item.delete", ItemID: item}) != nil {
				return true, mediaOutcome{contract.Failed, "provider_disconnected"}
			}
			if in.response != "" {
				return true, t.mute(ctx, in.response, false)
			}
			return true, mediaOutcome{}
		}
	case "response.output_audio.delta", "response.output_audio.done", "response.output_audio_transcript.delta", "response.output_audio_transcript.done", "response.function_call_arguments.done":
		id := e.ResponseID
		if id == "" {
			id = t.active
		}
		_, muted := t.muted[id]
		return muted, mediaOutcome{}
	}
	return false, mediaOutcome{}
}
