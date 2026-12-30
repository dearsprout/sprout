package realtime

import (
	contract "github.com/dearsprout/sprout/internal/features/voice/contract"

	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"github.com/coder/websocket"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func TestMediaIdleActivity(t *testing.T) {
	start := time.Unix(1, 0)
	type step struct {
		at, expires int
		event, id   string
		audible     bool
	}
	tests := []struct {
		name  string
		mode  contract.Mode
		steps []step
	}{
		{"VAD and reply overlap", contract.ModeVAD, []step{
			{10, 120, "input_audio_buffer.append", "", true},
			{20, 320, "input_audio_buffer.speech_started", "", false},
			{30, 320, "response.created", "reply", false},
			{40, 320, "input_audio_buffer.speech_stopped", "", false},
			{45, 320, "response.output_audio.delta", "reply", true},
			{50, 170, "response.done", "reply", false},
			{60, 170, "response.output_audio.delta", "reply", true},
		}},
		{"manual and assistant audio", contract.ModeManual, []step{
			{10, 120, "input_audio_buffer.append", "", false},
			{20, 140, "input_audio_buffer.append", "", true},
			{30, 140, "response.output_audio.delta", "greeting", false},
			{40, 160, "response.output_audio.delta", "greeting", true},
		}},
		{"busy without speech", contract.ModeVAD, []step{
			{100, 300, "response.created", "reply", false},
			{270, 300, "response.created", "reply", false},
			{285, 300, "response.output_audio.delta", "reply", false},
			{290, 300, "response.done", "reply", false},
		}},
		{"new speech after hold expires", contract.ModeVAD, []step{
			{40, 340, "input_audio_buffer.speech_started", "", false},
			{225, 340, "input_audio_buffer.append", "", false},
			{230, 350, "input_audio_buffer.append", "", true},
			{235, 350, "input_audio_buffer.speech_stopped", "", false},
		}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			idle := newMediaIdle(start, test.mode, mediaIdleTimeout, mediaBusyHold)
			for _, item := range test.steps {
				idle.update(start.Add(time.Duration(item.at)*time.Second), item.event, item.id, item.audible)
				if got := idle.expiresAt().Sub(start); got != time.Duration(item.expires)*time.Second {
					t.Fatalf("%s at %ds expires after %s, want %ds", item.event, item.at, got, item.expires)
				}
			}
		})
	}
}

func TestPCMActivitySeparatesSignalFromValidity(t *testing.T) {
	for _, sample := range []int16{0, 255, -255, 256, -256, -32768} {
		pcm := make([]byte, 960)
		for offset := 0; offset < len(pcm); offset += 2 {
			binary.LittleEndian.PutUint16(pcm[offset:], uint16(sample))
		}
		samples, audible := pcmActivity(base64.StdEncoding.EncodeToString(pcm), MaxInputBytes)
		if samples != len(pcm)/2 || audible != (sample >= 256 || sample <= -256) {
			t.Fatalf("sample %d: samples=%v audible=%v", sample, samples, audible)
		}
	}
	if samples, _ := pcmActivity("AA==", MaxInputBytes); samples != 0 {
		t.Fatal("accepted an unaligned sample")
	}
}

func TestMediaIdleResumesSilenceWhenBusyEnds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		idle := newMediaIdle(time.Now(), contract.ModeVAD, mediaIdleTimeout, mediaBusyHold)
		idle.observe("response.created", "reply", false)
		finished := make(chan mediaOutcome, 1)
		go func() { finished <- idle.wait(ctx) }()
		synctest.Wait()
		time.Sleep(45 * time.Second)
		idle.observe("response.done", "reply", false)
		synctest.Wait()
		time.Sleep(mediaIdleTimeout - time.Second)
		synctest.Wait()
		select {
		case got := <-finished:
			t.Fatalf("ended before remaining silence elapsed: %+v", got)
		default:
		}
		time.Sleep(time.Second)
		synctest.Wait()
		select {
		case got := <-finished:
			if got != (mediaOutcome{contract.Ended, "voice_call_idle_timeout"}) {
				t.Fatalf("unexpected outcome: %+v", got)
			}
		default:
			t.Fatal("timer did not resume after response finished")
		}
	})
}

func TestMediaIdleIgnoresSilentPCMAndPong(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	const idleTimeout = 250 * time.Millisecond
	silence := base64.StdEncoding.EncodeToString(make([]byte, 960))
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		socket, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer socket.CloseNow()
		var setup struct{ Session json.RawMessage }
		_, raw, err := socket.Read(ctx)
		if err != nil || json.Unmarshal(raw, &setup) != nil {
			t.Errorf("upstream setup: %s, %v", raw, err)
			return
		}
		if err := writeFrame(ctx, socket, struct {
			Type    string          `json:"type"`
			Session json.RawMessage `json:"session"`
		}{"session.updated", setup.Session}); err != nil {
			t.Error(err)
			return
		}
		index := 0
		for {
			_, raw, err := socket.Read(ctx)
			if err != nil {
				return
			}
			clientFrame, err := decodeClientFrame(raw)
			if err != nil || clientFrame.Audio != silence {
				t.Errorf("upstream audio was altered: %v", err)
				return
			}
			if err := writeFrame(ctx, socket, providerEvent{
				Type: "response.output_audio.delta", ResponseID: "reply", ItemID: "item",
				OutputIndex: &index, ContentIndex: &index, Delta: silence,
			}); err != nil {
				return
			}
		}
	}))
	defer upstream.Close()
	provider, err := fixtureNewRealtimeProvider(RealtimeConfig{URL: "ws" + strings.TrimPrefix(upstream.URL, "http"), Model: "fixture"})
	if err != nil {
		t.Fatal(err)
	}
	manager := NewManager(ctx, provider, nil, nil)
	start, _, err := manager.Start(ctx, "chat", contract.StartRequest{ID: "silence", Mode: contract.ModeManual})
	if err != nil {
		t.Fatal(err)
	}
	app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reservation, err := manager.ReserveMedia("chat", start.Call.ID, start.MediaToken)
		if err != nil {
			t.Error(err)
			return
		}
		defer reservation.Release()
		socket, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer socket.CloseNow()
		media, err := reservation.Commit(r.Context())
		if err != nil {
			t.Error(err)
			return
		}
		media.(*Media).serve(socket, idleTimeout, mediaBusyHold)
	}))
	defer app.Close()
	socket, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(app.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer socket.CloseNow()
	for _, status := range []contract.Status{contract.Connecting, contract.Active} {
		_, raw, err := socket.Read(ctx)
		var frame callStateFrame
		if err != nil || json.Unmarshal(raw, &frame) != nil || frame.Call.Status != status {
			t.Fatalf("expected %s state, got %s (%v)", status, raw, err)
		}
	}

	sent := make(chan int, 1)
	go func() {
		pongs := 0
		defer func() { sent <- pongs }()
		ticker := time.NewTicker(20 * time.Millisecond)
		defer ticker.Stop()
		for {
			if writeFrame(ctx, socket, clientFrame{Type: "input_audio_buffer.append", Audio: silence}) != nil || socket.Ping(ctx) != nil {
				return
			}
			pongs++
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
	played := 0
	for {
		_, raw, err := socket.Read(ctx)
		if err != nil {
			t.Fatalf("missing terminal state: %v", err)
		}
		var frame struct {
			Type  string
			Call  contract.Call
			Delta string
		}
		if err := json.Unmarshal(raw, &frame); err != nil {
			t.Fatal(err)
		}
		if frame.Type == "call.state" {
			if frame.Call.Status != contract.Ended || frame.Call.Reason != "voice_call_idle_timeout" {
				t.Fatalf("unexpected terminal state: %+v", frame.Call)
			}
			break
		}
		if frame.Type != "response.output_audio.delta" || frame.Delta != silence {
			t.Fatalf("unexpected media: %s", raw)
		}
		played++
	}
	if _, _, err := socket.Read(ctx); websocket.CloseStatus(err) != websocket.StatusNormalClosure {
		t.Fatalf("idle close: %v", err)
	}
	if pongs := <-sent; pongs < 2 || played < 2 {
		t.Fatalf("did not exercise continuing media and pongs: frames=%d pongs=%d", played, pongs)
	}
	call, err := manager.Get("chat", start.Call.ID)
	if err != nil || call.Status != contract.Ended || call.Reason != "voice_call_idle_timeout" {
		t.Fatalf("readback differs from terminal state: %+v, %v", call, err)
	}
	if err := manager.Wait(ctx); err != nil {
		t.Fatal(err)
	}
}
