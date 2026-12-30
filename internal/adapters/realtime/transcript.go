package realtime

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	contract "github.com/dearsprout/sprout/internal/features/voice/contract"
	"github.com/dearsprout/sprout/internal/shared/telemetry"
)

// SessionBridge is injected by composition. The adapter never reads product storage.
type SessionBridge interface {
	Prepare(context.Context, contract.Session) (contract.Context, error)
	Observe(context.Context, contract.Session, contract.Event) error
	End(context.Context, contract.Session) error
}

func (m *Manager) SetSessionBridge(b SessionBridge) { m.bridge = b }

type transcriptObserver struct {
	opening       *openingTurn
	gate          *confirmation
	mu            sync.Mutex
	bridge        SessionBridge
	call          contract.Session
	active, last  string
	vad           bool
	interrupted   string
	count         int
	latestUser    string
	responseUsers map[string]string
	itemResponses map[string]string
	waitForASR    time.Duration
	deadlines     map[string]time.Time // A zero deadline denotes a resolved input.
	wake          chan struct{}
}

func newTranscriptObserver(bridge SessionBridge, call contract.Session, wait time.Duration) *transcriptObserver {
	return &transcriptObserver{
		bridge: bridge, call: call, waitForASR: wait,
		responseUsers: make(map[string]string), itemResponses: make(map[string]string),
		deadlines: make(map[string]time.Time), wake: make(chan struct{}, 1),
	}
}

func (t *transcriptObserver) provider(ctx context.Context, e providerEvent) (err error) {
	if t == nil || t.bridge == nil {
		return nil
	}
	if t.gate != nil {
		defer func() {
			if err == nil {
				t.gate.provider(e)
			}
		}()
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.count++
	id := e.EventID
	if id == "" {
		id = fmt.Sprintf("wire:%d", t.count)
	} else {
		id = "provider:" + id
	}
	v := contract.Event{ID: id, ItemID: e.ItemID, ResponseID: e.ResponseID}
	if e.ContentIndex != nil {
		v.ContentIndex = *e.ContentIndex
	}
	switch e.Type {
	case "response.created":
		if e.Response != nil {
			t.active = e.Response.ID
			t.last = t.active
			if _, seen := t.responseUsers[t.active]; !seen {
				t.responseUsers[t.active] = t.latestUser
			}
		}
		return nil
	case "response.output_audio.delta":
		if e.ItemID != "" {
			t.itemResponses[e.ItemID] = e.ResponseID
		}
		return nil
	case "input_audio_buffer.committed":
		if e.ItemID != "" {
			t.latestUser = e.ItemID
		}
		return nil
	case "sprout.echo":
		v.Type = "user.echo"
		if t.latestUser == e.ItemID {
			t.latestUser = ""
		}
		// Release an oral confirmation waiting on this item, without an answer.
		e.Type = "conversation.item.input_audio_transcription.failed"
	case "conversation.item.input_audio_transcription.completed":
		v.Type = "user.final"
		v.Text = e.Transcript
	case "conversation.item.input_audio_transcription.failed":
		if v.ItemID == "" {
			return nil // An uncorrelated failure cannot release another input.
		}
		v.Type = "user.failed"
	case "response.output_audio_transcript.delta", "response.output_audio_transcript.done":
		v.Type = "assistant.delta"
		v.Text = e.Delta
		if e.Type == "response.output_audio_transcript.done" {
			v.Type = "assistant.final"
			v.Text = e.Transcript
		}
		// Response/output/content identity remains stable even on providers which omit item_id on text events.
		if v.ResponseID == "" {
			v.ResponseID = t.active
		}
		if v.ResponseID == "" {
			return errFrame
		}
		output := 0
		if e.OutputIndex != nil {
			output = *e.OutputIndex
		}
		v.ItemID = fmt.Sprintf("%s:%d", v.ResponseID, output)
		v.UserItemID = t.responseUsers[v.ResponseID]
	case "response.done":
		if e.Response == nil {
			return errFrame
		}
		v.ResponseID = e.Response.ID
		v.Type = "interrupt"
		// In VAD calls a provider cancellation by itself is not proof that
		// the user spoke. Only a confirmed barge-in or explicit cancel is.
		if e.Response.Status == "completed" || t.vad && e.Response.Status == "cancelled" && t.interrupted != v.ResponseID {
			v.Type = "response.completed"
		}
		if t.active == v.ResponseID {
			t.active = ""
		}
	case "sprout.interrupt":
		t.interrupted = v.ResponseID
		v.Type = "interrupt"
	case "conversation.item.truncated":
		if t.vad {
			return nil
		} // Already projected at confirmation.
		v.ResponseID = t.itemResponses[e.ItemID]
		if v.ResponseID == "" {
			return nil
		}
		v.Type = "interrupt"
	default:
		return nil
	}
	// A hangup must not roll back a provider frame already being persisted.
	writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), writeTimeout)
	defer cancel()
	if err := t.bridge.Observe(writeCtx, t.call, v); err != nil {
		return err
	}
	if v.Type == "user.final" || v.Type == "user.failed" || v.Type == "user.echo" {
		t.deadlines[v.ItemID] = time.Time{}
	}
	if _, seen := t.deadlines[v.UserItemID]; v.UserItemID != "" && !seen {
		t.deadlines[v.UserItemID] = time.Now().Add(t.waitForASR)
		select {
		case t.wake <- struct{}{}:
		default:
		}
	}
	return nil
}

// One call-scoped worker releases buffered text even if the wire goes silent.
// Later deltas never extend the first deadline. Teardown joins this worker
// before End drains whatever remains in SQLite.
func (t *transcriptObserver) wait(ctx context.Context) mediaOutcome {
	for ctx.Err() == nil {
		t.mu.Lock()
		var next time.Time
		var item string
		for id, deadline := range t.deadlines {
			if !deadline.IsZero() && (next.IsZero() || deadline.Before(next)) {
				next, item = deadline, id
			}
		}
		if item != "" && !time.Now().Before(next) {
			err := t.bridge.Observe(ctx, t.call, contract.Event{Type: "user.timeout", ItemID: item})
			t.deadlines[item] = time.Time{}
			t.mu.Unlock()
			if err != nil && ctx.Err() == nil {
				slog.Warn("voice transcript timeout release failed", telemetry.FailureAt("voice.release", err))
				return mediaOutcome{contract.Failed, "transcript_unavailable"}
			}
			continue
		}
		t.mu.Unlock()
		var expiry <-chan time.Time
		if item != "" {
			expiry = time.After(time.Until(next))
		}
		select {
		case <-ctx.Done():
		case <-t.wake:
		case <-expiry:
		}
	}
	return mediaOutcome{}
}

func (t *transcriptObserver) client(ctx context.Context, e clientFrame) error {
	if t == nil || t.bridge == nil {
		return nil
	}
	if e.Type != "response.cancel" && e.Type != "conversation.item.truncate" {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	response := e.ResponseID
	if e.Type == "conversation.item.truncate" {
		if t.vad {
			return nil
		}
		response = t.itemResponses[e.ItemID]
	} else if response == "" {
		response = t.last
	}
	if response == "" {
		return nil
	}
	t.count++
	t.interrupted = response
	id := fmt.Sprintf("client:%d", t.count)
	if e.EventID != "" {
		id = "client:" + e.EventID
	}
	return t.bridge.Observe(ctx, t.call, contract.Event{ID: id, Type: "interrupt", ResponseID: response})
}

func (t *transcriptObserver) userForResponse(id string) string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.responseUsers[id]
}
