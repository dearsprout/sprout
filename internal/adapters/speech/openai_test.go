package speech

import (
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

func TestOpenAITranscriptionMatchesCommittedItem(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("intent") != "transcription" || r.URL.Query().Has("model") || r.Header.Get("OpenAI-Beta") != "" {
			t.Error("expected OpenAI transcription WebSocket")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.CloseNow()
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		defer cancel()
		send := func(raw string) error { return conn.Write(ctx, websocket.MessageText, []byte(raw)) }
		if send(`{"type":"session.created"}`) != nil {
			return
		}
		_, raw, err := conn.Read(ctx)
		var update struct {
			Type    string
			Session struct {
				Type  string
				Audio struct {
					Input struct {
						Format        struct{ Rate int }
						Transcription struct{ Model string }
						TurnDetection json.RawMessage `json:"turn_detection"`
					}
				}
			}
		}
		if err != nil || json.Unmarshal(raw, &update) != nil || update.Type != "session.update" ||
			update.Session.Type != "transcription" || update.Session.Audio.Input.Format.Rate != 24000 ||
			update.Session.Audio.Input.Transcription.Model != "custom-transcribe" ||
			string(update.Session.Audio.Input.TurnDetection) != "null" {
			t.Error("incorrect OpenAI ASR setup")
			return
		}
		if send(`{"type":"session.updated"}`) != nil {
			return
		}
		total := 0
		for {
			_, raw, err := conn.Read(ctx)
			var frame struct{ Type, Audio string }
			if err != nil || json.Unmarshal(raw, &frame) != nil {
				return
			}
			switch frame.Type {
			case "input_audio_buffer.append":
				pcm, err := base64.StdEncoding.DecodeString(frame.Audio)
				if err != nil {
					t.Error(err)
					return
				}
				total += len(pcm)
			case "input_audio_buffer.commit":
				if total != 4800 {
					t.Errorf("expected resampled 4800 bytes, got %d", total)
				}
				for _, event := range []string{
					`{"type":"conversation.item.input_audio_transcription.completed","item_id":"old","transcript":"wrong"}`,
					`{"type":"conversation.item.input_audio_transcription.delta","item_id":"selected","delta":"测试"}`,
					`{"type":"input_audio_buffer.committed","item_id":"selected"}`,
					`{"type":"conversation.item.input_audio_transcription.completed","item_id":"selected","transcript":"测试成功"}`,
				} {
					if send(event) != nil {
						return
					}
				}
				return
			default:
				t.Errorf("unexpected OpenAI frame %s", frame.Type)
				return
			}
		}
	}))
	defer server.Close()
	adapter, err := fixtureNewASR(ASRConfig{Protocol: OpenAIASR, URL: "ws" + strings.TrimPrefix(server.URL, "http"), Model: "custom-transcribe"})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	got, err := adapter.Transcribe(ctx, make([]byte, 3200))
	if err != nil || got != "测试成功" {
		t.Fatalf("transcript %q: %v", got, err)
	}
}
