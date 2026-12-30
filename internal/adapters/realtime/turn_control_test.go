package realtime

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	contract "github.com/dearsprout/sprout/internal/features/voice/contract"
)

type turnFixture struct {
	*turnControl
	up     []clientFrame
	down   []providerEvent
	bridge testBridge
}

func newTurnFixture(protocol string) *turnFixture {
	f := &turnFixture{}
	f.turnControl = &turnControl{
		provider: &RealtimeProvider{protocol: protocol, bargeIn: 500 * time.Millisecond, transcriptWait: time.Second},
		observer: newTranscriptObserver(&f.bridge, contract.Session{}, time.Second),
		sendUp:   func(_ context.Context, frame clientFrame) error { f.up = append(f.up, frame); return nil },
		sendDown: func(_ context.Context, frame any) error { f.down = append(f.down, frame.(providerEvent)); return nil },
		wake:     make(chan struct{}, 1), decided: make(map[string]bool),
	}
	f.observer.vad = true
	return f
}

func (f *turnFixture) event(t *testing.T, e providerEvent) {
	t.Helper()
	consumed, res := f.observe(t.Context(), e)
	if res.reason != "" {
		t.Fatal(res)
	}
	if !consumed {
		if err := f.observer.provider(t.Context(), e); err != nil {
			t.Fatal(err)
		}
	}
}

func (f *turnFixture) audioFrame(t *testing.T, audible bool) int {
	t.Helper()
	batch, res := f.microphone(t.Context(), clientFrame{Type: "input_audio_buffer.append", audible: audible, samples: 480})
	if res.reason != "" {
		t.Fatal(res)
	}
	return len(batch)
}

func (f *turnFixture) start(t *testing.T) {
	f.event(t, providerEvent{Type: "response.created", Response: &providerResponse{ID: "r"}})
	f.event(t, providerEvent{Type: "input_audio_buffer.speech_started", ItemID: "u"})
}

func (f *turnFixture) stop(t *testing.T) {
	f.event(t, providerEvent{Type: "input_audio_buffer.speech_stopped", ItemID: "u"})
	f.event(t, providerEvent{Type: "input_audio_buffer.committed", ItemID: "u"})
}

func TestShortEchoWithLongVADHangover(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		f := newTurnFixture("openai-realtime")
		go f.wait(ctx)
		f.start(t)
		for i := range 60 {
			f.audioFrame(t, i < 4)
			time.Sleep(20 * time.Millisecond)
		}
		f.stop(t)
		f.event(t, providerEvent{Type: "conversation.item.input_audio_transcription.completed", ItemID: "u", Transcript: "late"})
		synctest.Wait()
		if len(f.up) != 1 || f.up[0].Type != "conversation.item.delete" || f.up[0].ItemID != "u" || len(f.down) != 0 || len(f.bridge.events) != 0 || f.observer.latestUser != "" {
			t.Fatalf("echo leaked: %+v %+v %+v", f.up, f.down, f.bridge.events)
		}
	})
}

func TestSustainedSpeechInterruptsBeforeStop(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		f := newTurnFixture("openai-realtime")
		go f.wait(ctx)
		f.start(t)
		time.Sleep(499 * time.Millisecond)
		synctest.Wait()
		f.mu.Lock()
		early := len(f.up) != 0
		f.mu.Unlock()
		if early {
			t.Fatal("early cancel")
		}
		time.Sleep(time.Millisecond)
		synctest.Wait()
		if len(f.up) != 1 || f.up[0].Type != "response.cancel" || f.up[0].ResponseID != "r" || len(f.down) != 1 || f.down[0].Type != "sprout.interrupt" || f.down[0].ResponseID != "r" || len(f.bridge.events) != 1 || f.bridge.events[0].Type != "interrupt" {
			t.Fatalf("missing interruption %+v %+v", f.up, f.down)
		}
		f.stop(t)
		f.event(t, providerEvent{Type: "input_audio_buffer.committed", ItemID: "u"})
		if len(f.up) != 2 || f.up[1].Type != "response.create" || f.observer.latestUser != "u" {
			t.Fatal(f.up)
		}
	})
}

func TestShortSpeechASRAndPlaybackTail(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		f := newTurnFixture("openai-realtime")
		f.provider.inputTranscriptionModel = "asr"
		go f.wait(ctx)
		f.event(t, providerEvent{Type: "response.created", Response: &providerResponse{ID: "r"}})
		f.playback(true)
		f.event(t, providerEvent{Type: "response.done", Response: &providerResponse{ID: "r", Status: "completed"}})
		f.event(t, providerEvent{Type: "input_audio_buffer.speech_started", ItemID: "u"})
		f.stop(t)
		if len(f.up) > 0 {
			t.Fatal("did not wait for ASR")
		}
		f.event(t, providerEvent{Type: "conversation.item.input_audio_transcription.completed", ItemID: "u", Transcript: "停！"})
		time.Sleep(2 * time.Second)
		synctest.Wait()
		if len(f.up) != 1 || f.up[0].Type != "response.create" || len(f.down) != 2 || f.down[0].Type != "sprout.interrupt" || f.down[0].ResponseID != "r" || f.bridge.events[len(f.bridge.events)-1].Text != "停！" {
			t.Fatalf("playback tail %+v %+v", f.up, f.down)
		}
	})
}

func TestQwenHoldsOnlyWhileSpeaking(t *testing.T) {
	for _, protocol := range []string{DashScopeOmni, TokenPlanAudio} {
		f := newTurnFixture(protocol)
		if f.audioFrame(t, true) != 1 {
			t.Fatal("delayed idle speech")
		}
		f.event(t, providerEvent{Type: "response.created", Response: &providerResponse{ID: "r"}})
		for range 4 {
			if f.audioFrame(t, true) != 0 {
				t.Fatal("forwarded echo")
			}
		}
		for range 10 {
			f.audioFrame(t, false)
		}
		for range 24 {
			if f.audioFrame(t, true) != 0 {
				t.Fatal("early release")
			}
		}
		if len(f.up) != 0 || len(f.bridge.events) != 0 {
			t.Fatal("early interruption")
		}
		if f.audioFrame(t, true) != 25 || len(f.up) != 1 || f.up[0].Type != "response.cancel" || f.up[0].ResponseID != "" || len(f.down) != 1 {
			t.Fatal(f.up)
		}
		f.stop(t)
		if len(f.up) != 1 {
			t.Fatal("duplicate automatic reply")
		}
	}
}

func TestVoiceLocalFrameBounds(t *testing.T) {
	for _, invalid := range []string{`{"type":"sprout.playback"}`, `{"type":"sprout.interrupt","responseId":"x"}`, `{"type":"sprout.audio_stats","stats":{"unknown":1}}`, `{"type":"sprout.audio_stats","stats":{"echoGain":"text"}}`, `{"type":"sprout.audio_stats","stats":{"bargeIns":null}}`, `{"type":"sprout.audio_stats","stats":{"passedChunks":-1}}`, `{"type":"sprout.audio_stats","stats":{"bargeIns":1e90}}`, `{"type":"sprout.audio_stats","stats":{"echoGain":0}}` + strings.Repeat(" ", 1024)} {
		if _, err := decodeClientFrame([]byte(invalid)); err == nil {
			t.Fatal("accepted invalid frame")
		}
	}
	for _, key := range []string{"bargeMicDbfs", "bargeThresholdDbfs", "bargeMatch"} {
		for _, invalid := range []string{"null", "true", `"1"`, "-1e10"} {
			if _, err := decodeClientFrame([]byte(`{"type":"sprout.audio_stats","stats":{"` + key + `":` + invalid + `}}`)); err == nil {
				t.Fatal("accepted invalid value", key, invalid)
			}
		}
	}
	if _, err := decodeClientFrame([]byte(`{"type":"sprout.audio_stats","stats":{"passedChunks":1}}`)); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	old := slog.Default()
	defer slog.SetDefault(old)
	slog.SetDefault(slog.New(slog.NewJSONHandler(&out, nil)))
	frame, err := decodeClientFrame([]byte(`{"type":"sprout.audio_stats","eventId":"secret","stats":{"suppressedChunks":5,"passedChunks":100,"bargeIns":2,"echoGain":0.01,"micDbfsP50":-80,"micDbfsP95":-40,"refDbfsP95":-12,"bargeMicDbfs":-35,"bargeThresholdDbfs":-39,"bargeMatch":0.4}}`))
	if err != nil {
		t.Fatal(err)
	}
	frame.logStats("test-call")
	var got map[string]any
	if json.Unmarshal(out.Bytes(), &got) != nil || got["call_id"] != "test-call" || got["level"] != "INFO" || got["micDbfsP50"] != -80.0 ||
		got["bargeMicDbfs"] != -35.0 || got["bargeThresholdDbfs"] != -39.0 || got["bargeMatch"] != 0.4 || strings.Contains(out.String(), "secret") {
		t.Fatal(out.String())
	}
}

func TestVADDoesNotProjectTruncationAsSpeech(t *testing.T) {
	f := newTurnFixture("openai-realtime")
	f.start(t)
	f.event(t, providerEvent{Type: "response.output_audio.delta", ResponseID: "r", ItemID: "speaker"})
	if err := f.observer.client(t.Context(), clientFrame{Type: "conversation.item.truncate", ItemID: "speaker"}); err != nil {
		t.Fatal(err)
	}
	f.event(t, providerEvent{Type: "conversation.item.truncated", ItemID: "speaker"})
	f.stop(t)
	f.event(t, providerEvent{Type: "response.done", Response: &providerResponse{ID: "r", Status: "cancelled"}})
	if len(f.bridge.events) != 1 || f.bridge.events[0].Type != "response.completed" {
		t.Fatal(f.bridge.events)
	}
}

func TestVoiceDurationIncludesUplinkWhileWaitingForVAD(t *testing.T) {
	f := newTurnFixture("openai-realtime")
	f.event(t, providerEvent{Type: "response.created", Response: &providerResponse{ID: "r"}})
	for range 10 {
		f.audioFrame(t, true)
	}
	f.event(t, providerEvent{Type: "input_audio_buffer.speech_started", ItemID: "u"})
	for range 14 {
		f.audioFrame(t, true)
	}
	if len(f.up) != 0 {
		t.Fatal("early interrupt")
	}
	f.audioFrame(t, true)
	if len(f.up) != 1 || f.up[0].Type != "response.cancel" {
		t.Fatal(f.up)
	}
}
