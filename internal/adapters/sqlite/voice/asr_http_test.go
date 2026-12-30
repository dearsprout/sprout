package voice_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/dearsprout/sprout/internal/adapters/speech"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	contract "github.com/dearsprout/sprout/internal/features/voice/contract"
	server "github.com/dearsprout/sprout/internal/transport/http"
)

func TestDedicatedASRStreamingAndUpload(t *testing.T) {
	store, ctx := sqltest.Database(t)
	chat, err := store.CreateSession(ctx, chatdata.SessionInput{Title: "ASR fixture"})
	sqltest.Require(t, err)
	pcm := bytes.Repeat([]byte{7, 1}, 1600)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("model") != speech.ASRModel || r.Header.Get("Authorization") != "Bearer fixture" {
			t.Error("missing explicit transcription model or key")
			w.WriteHeader(401)
			return
		}
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.CloseNow()
		ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
		defer cancel()
		send := func(raw string) bool { return conn.Write(ctx, websocket.MessageText, []byte(raw)) == nil }
		if !send(`{"type":"session.created"}`) {
			return
		}
		_, raw, err := conn.Read(ctx)
		var update struct {
			Type    string
			Session struct {
				SampleRate int             `json:"sample_rate"`
				Format     string          `json:"input_audio_format"`
				Mode       json.RawMessage `json:"turn_detection"`
			}
		}
		if err != nil || json.Unmarshal(raw, &update) != nil || update.Type != "session.update" || update.Session.SampleRate != 16000 || update.Session.Format != "pcm" {
			t.Error("unexpected ASR session configuration")
			return
		}
		manual := string(update.Session.Mode) == "null"
		if !manual && !bytes.Contains(update.Session.Mode, []byte("server_vad")) {
			t.Error("missing dictation VAD")
			return
		}
		if !send(`{"type":"session.updated"}`) {
			return
		}
		committed := false
		for {
			_, raw, err := conn.Read(ctx)
			if err != nil {
				return
			}
			var frame struct{ Type, Audio string }
			if json.Unmarshal(raw, &frame) != nil {
				t.Error("invalid ASR event")
				return
			}
			switch frame.Type {
			case "input_audio_buffer.append":
				if frame.Audio != base64.StdEncoding.EncodeToString(pcm) {
					t.Error("changed transcription audio")
					return
				}
				if !manual && !send(`{"type":"conversation.item.input_audio_transcription.text","item_id":"a","text":"语音","stash":"草稿"}`) {
					return
				}
			case "input_audio_buffer.commit":
				committed = true
			case "session.finish":
				if manual != committed {
					t.Error("unexpected commit policy")
					return
				}
				send(`{"type":"conversation.item.input_audio_transcription.completed","item_id":"a","transcript":"语音草稿。"}`)
				send(`{"type":"conversation.item.input_audio_transcription.completed","item_id":"a","transcript":"语音草稿。"}`)
				send(`{"type":"conversation.item.input_audio_transcription.completed","item_id":"b","transcript":"接着一句。"}`)
				send(`{"type":"session.finished"}`)
				_ = conn.Close(websocket.StatusNormalClosure, "finished")
				return
			default:
				t.Errorf("transcription forwarded unexpected event %s", frame.Type)
				return
			}
		}
	}))
	defer upstream.Close()
	asr, err := speech.NewASR(speech.ASRConfig{Network: sqltest.Route(t), URL: "ws" + strings.TrimPrefix(upstream.URL, "http"), APIKey: "fixture"})
	sqltest.Require(t, err)
	app := httptest.NewServer(server.New(store, server.Config{ASR: asr}))
	defer app.Close()
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	base := app.URL + "/api/v1/sessions/" + chat.ID + "/speech/transcriptions"
	req, err := http.NewRequestWithContext(ctx, "POST", base, bytes.NewReader(pcm))
	sqltest.Require(t, err)
	req.Header.Set("Content-Type", "application/octet-stream")
	resp, err := http.DefaultClient.Do(req)
	sqltest.Require(t, err)
	body, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	sqltest.Require(t, err)
	var transcript contract.ASREvent
	sqltest.Require(t, json.Unmarshal(body, &transcript))
	want := "语音草稿。\n接着一句。"
	if resp.StatusCode != 200 || transcript.Text != want {
		t.Fatalf("upload result %d %s", resp.StatusCode, body)
	}

	ws := "ws" + strings.TrimPrefix(base, "http") + "/stream"
	conn, _, err := websocket.Dial(ctx, ws, &websocket.DialOptions{Subprotocols: []string{contract.ASRProtocol}})
	sqltest.Require(t, err)
	defer conn.CloseNow()
	read := func() contract.ASREvent {
		t.Helper()
		_, b, err := conn.Read(ctx)
		sqltest.Require(t, err)
		var e contract.ASREvent
		sqltest.Require(t, json.Unmarshal(b, &e))
		return e
	}
	if e := read(); e.Type != "ready" {
		t.Fatal(e)
	}
	sqltest.Require(t, conn.Write(ctx, websocket.MessageBinary, pcm))
	if e := read(); e.Type != "partial" || e.Text != "语音草稿" {
		t.Fatal(e)
	}
	sqltest.Require(t, conn.Write(ctx, websocket.MessageText, []byte(`{"type":"finish"}`)))
	for {
		e := read()
		if e.Type == "final" {
			if e.Text != want {
				t.Fatal(e)
			}
			break
		}
		if e.Type != "partial" {
			t.Fatal(e)
		}
	}
	_, _, err = conn.Read(ctx)
	if websocket.CloseStatus(err) != websocket.StatusNormalClosure {
		t.Fatal(err)
	}
	messages, err := store.Messages(ctx, chat.ID, 10)
	sqltest.Require(t, err)
	if len(messages) != 0 {
		t.Fatalf("dictation inserted %d messages", len(messages))
	}
}
