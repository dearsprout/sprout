package realtime

import (
	contract "github.com/dearsprout/sprout/internal/features/voice/contract"

	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func TestTokenPlanAcceptsOmittedInputFormat(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.CloseNow()
		ctx, stop := context.WithTimeout(r.Context(), 3*time.Second)
		defer stop()
		if writeFrame(ctx, conn, map[string]string{"type": "session.created"}) != nil {
			return
		}
		_, raw, err := conn.Read(ctx)
		var update omniControl
		if err != nil || json.Unmarshal(raw, &update) != nil || update.Type != "session.update" ||
			update.Session.InputAudioFormat != "pcm" || update.Session.OutputAudioFormat != "pcm" ||
			update.Session.Voice != "longanqian" || update.Session.TurnDetection == nil {
			t.Error("unexpected Token Plan session update")
			return
		}
		_ = conn.Write(ctx, websocket.MessageText, []byte(`{"type":"session.updated","session":{"modalities":["audio","text"],"voice":"longanqian","input_audio_format":null,"output_audio_format":"pcm","turn_detection":{"type":"server_vad","threshold":0.6,"silence_duration_ms":1100}}}`))
		_, _, _ = conn.Read(ctx)
	}))
	defer server.Close()
	provider, err := fixtureNewRealtimeProvider(RealtimeConfig{Protocol: TokenPlanAudio, URL: "ws" + strings.TrimPrefix(server.URL, "http"), Model: TokenPlanCallModel})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	conn, voice, err := provider.open(ctx, contract.ModeVAD, "", "test", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()
	if voice != "longanqian" {
		t.Fatalf("unexpected voice %q", voice)
	}
}

func TestDashScopeOmniSessionAndFrames(t *testing.T) {
	for _, mode := range []contract.Mode{contract.ModeVAD, contract.ModeManual} {
		t.Run(string(mode), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Query().Get("model") != "qwen3.8-omni-flash-realtime" || r.Header.Get("Authorization") != "Bearer fixture" {
					t.Error("unexpected Omni credentials or model")
					w.WriteHeader(401)
					return
				}
				conn, err := websocket.Accept(w, r, nil)
				if err != nil {
					return
				}
				defer conn.CloseNow()
				ctx, stop := context.WithTimeout(r.Context(), 4*time.Second)
				defer stop()
				if writeFrame(ctx, conn, map[string]string{"type": "session.created"}) != nil {
					return
				}
				_, data, err := conn.Read(ctx)
				var update omniControl
				if err != nil || json.Unmarshal(data, &update) != nil || update.Type != "session.update" ||
					update.Session.Audio.Input.Format.SampleRate != 16000 || update.Session.Audio.Output.Format.SampleRate != 24000 ||
					update.Session.Audio.Output.Voice != "Tina" || update.Session.InputAudioTranscription == nil ||
					(update.Session.TurnDetection != nil) != (mode == contract.ModeVAD) {
					t.Error("incorrect DashScope Omni setup")
					return
				}
				update.Type = "session.updated"
				if writeFrame(ctx, conn, update) != nil {
					return
				}
				_ = writeFrame(ctx, conn, map[string]any{"type": "response.audio.delta", "delta": "AAEAAQ==", "item_id": "item", "response_id": "reply", "output_index": 0, "content_index": 0})
				_, _, _ = conn.Read(ctx)
			}))
			defer server.Close()
			p, err := fixtureNewRealtimeProvider(RealtimeConfig{InputTranscriptionModel: "qwen3-asr-flash-realtime", Protocol: DashScopeOmni, URL: "ws" + strings.TrimPrefix(server.URL, "http"), Model: "qwen3.8-omni-flash-realtime", APIKey: "fixture"})
			if err != nil {
				t.Fatal(err)
			}
			conn, voice, err := p.open(t.Context(), mode, "", "test", nil)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.CloseNow()
			if voice != "Tina" {
				t.Fatal(voice)
			}
			_, raw, err := conn.Read(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			value, err := decodeProviderEvent(raw)
			event, ok := value.(providerEvent)
			if err != nil || !ok || event.Type != "response.output_audio.delta" || event.Delta != "AAEAAQ==" {
				t.Fatalf("invalid output projection: %+v %v", value, err)
			}
		})
	}
}

func TestOmniResamplingContinuesAcrossAppendFrames(t *testing.T) {
	input := bytes.Repeat([]byte{0x40, 0x01}, 480)
	encode := base64.StdEncoding.EncodeToString
	var r omniResampler
	frame := clientFrame{Type: "input_audio_buffer.append", Audio: encode(input[:2])}
	if r.convert(&frame) {
		t.Fatal("output before enough input samples")
	}
	frame.Audio = encode(input[2:])
	if !r.convert(&frame) {
		t.Fatal("missing output")
	}
	data, err := base64.StdEncoding.DecodeString(frame.Audio)
	if err != nil || !bytes.Equal(data, bytes.Repeat([]byte{0x40, 0x01}, 320)) {
		t.Fatalf("bad 20 ms conversion, output has %d bytes", len(data))
	}
}
