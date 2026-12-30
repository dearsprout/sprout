package http

import (
	contract "github.com/dearsprout/sprout/internal/features/voice/contract"

	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/dearsprout/sprout/internal/adapters/realtime"
)

func TestVoiceDuplexOmniThroughPublicMedia(t *testing.T) {
	const delta = "AQACAAMABAA="
	input := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0x40, 0x01}, 480))
	converted := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0x40, 0x01}, 320))
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.CloseNow()
		ctx, done := context.WithTimeout(r.Context(), 8*time.Second)
		defer done()
		send := func(value string) bool { return conn.Write(ctx, websocket.MessageText, []byte(value)) == nil }
		if !send(`{"type":"session.created"}`) {
			return
		}
		_, raw, err := conn.Read(ctx)
		var update struct{ Session json.RawMessage }
		if err != nil || json.Unmarshal(raw, &update) != nil {
			t.Error("no Omni session update")
			return
		}
		if !send(`{"type":"session.updated","session":` + string(update.Session) + `}`) {
			return
		}
		_, raw, err = conn.Read(ctx)
		if err != nil {
			return
		}
		if !bytes.Contains(raw, []byte(converted)) {
			t.Error("Omni did not receive 16 kHz audio")
			return
		}
		if !send(`{"type":"response.created","response":{"id":"response-1","status":"in_progress"}}`) {
			return
		}
		if !send(`{"type":"response.audio.delta","response_id":"response-1","item_id":"item-1","output_index":0,"content_index":0,"delta":"` + delta + `"}`) {
			return
		}
		_, raw, err = conn.Read(ctx)
		if err != nil || !bytes.Contains(raw, []byte(`"type":"response.cancel"`)) || bytes.Contains(raw, []byte("response_id")) {
			t.Error("Omni cancel must precede the buffered user audio and omit the response id")
			return
		}
		for range 25 {
			_, raw, err = conn.Read(ctx)
			var frame struct{ Type, Audio string }
			if err != nil || json.Unmarshal(raw, &frame) != nil || frame.Type != "input_audio_buffer.append" || frame.Audio != converted {
				t.Error("lost buffered 16 kHz input")
				return
			}
		}
		send(`{"type":"response.done","response":{"id":"response-1","status":"cancelled"}}`)
		_, _, _ = conn.Read(ctx)
	}))
	defer upstream.Close()
	p, err := realtime.NewRealtimeProvider(realtime.RealtimeConfig{Network: fixtureRoute(t), URL: voiceWSURL(upstream.URL), Protocol: realtime.DashScopeOmni, Model: "qwen3.8-omni-flash-realtime"})
	if err != nil {
		t.Fatal(err)
	}
	app := httptest.NewServer(newTestServer(voiceFixtureStore{}, Config{Voice: realtime.NewManager(t.Context(), p, nil, nil)}))
	defer app.Close()
	const path = "/api/v1/sessions/chat-1/voice/calls"
	var start contract.StartResult
	voiceRequest(t, app, "POST", path, `{"id":"omni-call"}`, 201, &start)
	if start.Call.SupportsTruncate {
		t.Fatal("Omni advertised precise truncation")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, voiceWSURL(app.URL+path+"/omni-call/stream"), &websocket.DialOptions{
		Subprotocols: []string{contract.Protocol, contract.TokenProtocolPrefix + start.MediaToken},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()
	readVoiceState(t, ctx, conn, contract.Connecting)
	if call := readVoiceState(t, ctx, conn, contract.Active); call.Voice != "Tina" {
		t.Fatal(call)
	}
	write := func(data string) {
		t.Helper()
		if err := conn.Write(ctx, websocket.MessageText, []byte(data)); err != nil {
			t.Fatal(err)
		}
	}
	read := func(kind string) []byte {
		t.Helper()
		_, raw, err := conn.Read(ctx)
		if err != nil || !bytes.Contains(raw, []byte(`"type":"`+kind+`"`)) {
			t.Fatalf("wanted %s: %s %v", kind, raw, err)
		}
		return raw
	}
	write(`{"type":"input_audio_buffer.append","audio":"` + input + `"}`)
	read("response.created")
	if raw := read("response.output_audio.delta"); !bytes.Contains(raw, []byte(delta)) {
		t.Fatal(string(raw))
	}
	write(`{"type":"sprout.playback","playing":true}`)
	write(`{"type":"sprout.audio_stats","stats":{"passedChunks":1,"echoGain":0.04}}`)
	write(`{"type":"input_audio_buffer.append","audio":"` + input + `"}`)
	write(`{"type":"conversation.item.truncate","eventId":"cut","itemId":"item-1","contentIndex":0,"audioEndMs":5}`)
	if raw := read("error"); !bytes.Contains(raw, []byte("unsupported_operation")) || !bytes.Contains(raw, []byte(`"error":"当前通话不支持此操作。"`)) || !bytes.Contains(raw, []byte(`"eventId":"cut"`)) {
		t.Fatal(string(raw))
	}
	write(`{"type":"response.cancel","responseId":"old"}`)
	for range 24 {
		write(`{"type":"input_audio_buffer.append","audio":"` + input + `"}`)
	}
	if raw := read("sprout.interrupt"); !bytes.Contains(raw, []byte(`"responseId":"response-1"`)) {
		t.Fatal(string(raw))
	}
	read("response.done")
	voiceRequest(t, app, "POST", path+"/omni-call/end", "", 200, nil)
	readVoiceState(t, ctx, conn, contract.Ended)
}
