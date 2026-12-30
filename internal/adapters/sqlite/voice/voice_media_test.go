package voice_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/dearsprout/sprout/internal/adapters/realtime"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	identitydata "github.com/dearsprout/sprout/internal/features/identity/contract"
	productvoice "github.com/dearsprout/sprout/internal/features/voice"
	contract "github.com/dearsprout/sprout/internal/features/voice/contract"
	server "github.com/dearsprout/sprout/internal/transport/http"
)

type voiceDocuments struct{}

func (voiceDocuments) ReadContextDocuments() (identitydata.PersonaMarkdown, error) {
	return identitydata.PersonaMarkdown{}, nil
}

func TestVoiceTranscriptProviderOrdering(t *testing.T) {
	for _, protocol := range []string{"openai-realtime", realtime.DashScopeOmni, realtime.TokenPlanAudio} {
		t.Run(protocol, func(t *testing.T) {
			s, ctx := sqltest.Database(t)
			ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
			defer cancel()
			chat, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "voice wire"})
			sqltest.Require(t, err)
			peer := make(chan *websocket.Conn, 1)
			upstreamFrames := make(chan string, 16)
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				ws, err := websocket.Accept(w, r, nil)
				if err != nil {
					return
				}
				defer ws.CloseNow()
				if protocol != "openai-realtime" {
					if ws.Write(ctx, websocket.MessageText, []byte(`{"type":"session.created"}`)) != nil {
						return
					}
				}
				_, raw, err := ws.Read(ctx)
				var update struct{ Session json.RawMessage }
				if err != nil || json.Unmarshal(raw, &update) != nil {
					return
				}
				if ws.Write(ctx, websocket.MessageText, []byte(`{"type":"session.updated","session":`+string(update.Session)+`}`)) != nil {
					return
				}
				peer <- ws
				for {
					_, raw, err := ws.Read(ctx)
					if err != nil {
						return
					}
					select {
					case upstreamFrames <- string(raw):
					case <-ctx.Done():
						return
					}
				}
			}))
			defer upstream.Close()
			cfg := realtime.RealtimeConfig{URL: "ws" + strings.TrimPrefix(upstream.URL, "http"), Protocol: protocol, Model: "fixture", InputTranscriptionModel: "asr"}
			prefix := "response.audio_transcript."
			if protocol == "openai-realtime" {
				prefix = "response.output_audio_transcript."
			}
			if protocol == realtime.TokenPlanAudio {
				cfg.Model, cfg.InputTranscriptionModel = realtime.TokenPlanCallModel, ""
				cfg.Transcribe = func(ctx context.Context, pcm []byte) (string, error) {
					if bytes.Equal(pcm, bytes.Repeat([]byte{3}, 16000)) {
						return "系统直接。", nil
					}
					if !bytes.Equal(pcm, bytes.Repeat([]byte{7}, 16000)) {
						t.Error("wrong ASR audio")
					}
					<-ctx.Done()
					return "", ctx.Err()
				}
			}
			cfg.Network = sqltest.Route(t)
			p, err := realtime.NewRealtimeProvider(cfg)
			sqltest.Require(t, err)
			manager := realtime.NewManager(ctx, p, nil, nil)
			manager.SetSessionBridge(&productvoice.Service{Store: s, Documents: voiceDocuments{}})
			app := httptest.NewServer(server.New(s, server.Config{Voice: manager}))
			defer app.Close()
			start, _, err := manager.Start(ctx, chat.ID, contract.StartRequest{})
			sqltest.Require(t, err)
			url := "ws" + strings.TrimPrefix(app.URL, "http") + "/api/v1/sessions/" + chat.ID + "/voice/calls/" + start.Call.ID + "/stream"
			client, _, err := websocket.Dial(ctx, url, &websocket.DialOptions{Subprotocols: []string{contract.Protocol, contract.TokenProtocolPrefix + start.MediaToken}})
			sqltest.Require(t, err)
			defer func() {
				_ = client.CloseNow()
				sqltest.Require(t, manager.Wait(ctx))
			}()
			read := func(want string) {
				t.Helper()
				_, raw, err := client.Read(ctx)
				sqltest.Require(t, err)
				if !strings.Contains(string(raw), want) {
					t.Fatalf("want %s, got %s", want, raw)
				}
			}
			read("connecting")
			read("active")
			ws := <-peer
			expectUp := func(want string) {
				t.Helper()
				select {
				case got := <-upstreamFrames:
					if !strings.Contains(got, want) {
						t.Fatalf("expected upstream %s, got %s", want, got)
					}
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
			}
			send := func(raw string) {
				t.Helper()
				sqltest.Require(t, ws.Write(ctx, websocket.MessageText, []byte(raw)))
			}
			send(`{"type":"input_audio_buffer.committed","item_id":"u"}`)
			if protocol == "openai-realtime" {
				expectUp("response.create")
			}
			send(`{"type":"response.created","response":{"id":"r"}}`)
			send(`{"type":"` + prefix + `delta","response_id":"r","delta":"你"}`)
			send(`{"type":"` + prefix + `delta","response_id":"r","delta":"好"}`)
			send(`{"type":"` + prefix + `done","response_id":"r","transcript":"你好！"}`)
			if protocol == "openai-realtime" {
				send(`{"type":"input_audio_buffer.speech_started","item_id":"echo"}`)
				send(`{"type":"input_audio_buffer.speech_stopped","item_id":"echo"}`)
				send(`{"type":"input_audio_buffer.committed","item_id":"echo"}`)
				send(`{"type":"conversation.item.input_audio_transcription.completed","item_id":"echo","transcript":"……"}`)
				expectUp("conversation.item.delete")
				send(`{"type":"conversation.item.input_audio_transcription.completed","item_id":"echo","transcript":"迟到的回声"}`)
			}
			send(`{"type":"response.done","response":{"id":"r","status":"completed"}}`)
			kinds := []string{"committed", "response.created", "transcript.delta", "transcript.delta", "transcript.done"}
			if protocol == "openai-realtime" {
				kinds = append(kinds, "speech_started", "speech_stopped")
			}
			for _, kind := range append(kinds, "response.done") {
				read(kind)
			}
			m, err := s.Messages(ctx, chat.ID, 100)
			sqltest.Require(t, err)
			if len(m) != 0 {
				t.Fatal("assistant visible before input", m)
			}
			send(`{"type":"conversation.item.input_audio_transcription.completed","item_id":"u","transcript":"在吗"}`)
			read("transcription.completed")
			m, err = s.Messages(ctx, chat.ID, 100)
			sqltest.Require(t, err)
			if len(m) != 2 || m[0].Role != "user" || m[0].Text != "在吗" || m[1].Role != "assistant" || m[0].Seq >= m[1].Seq || m[1].Voice.Status != "completed" {
				t.Fatalf("messages %+v", m)
			}
			events, err := s.Events(ctx, chat.ID, 0, 100)
			sqltest.Require(t, err)
			var texts []string
			for _, e := range events {
				if e.Type != "message.created" && e.Type != "message.updated" {
					continue
				}
				var msg chatdata.Message
				sqltest.Require(t, json.Unmarshal(e.Data, &msg))
				texts = append(texts, msg.Text)
				if msg.Role == "assistant" && (msg.ID != m[1].ID || msg.Seq != m[1].Seq || msg.Voice.Revision != m[1].Voice.Revision) {
					t.Fatal("unstable assistant revision", msg)
				}
			}
			if !slices.Equal(texts, []string{"在吗", "你好！", "你好！", "你好！"}) {
				t.Fatalf("replay %v", texts)
			}
			send(`{"type":"input_audio_buffer.committed","item_id":"u2"}`)
			send(`{"type":"response.created","response":{"id":"r2"}}`)
			send(`{"type":"` + prefix + `done","response_id":"r2","transcript":"保留回答"}`)
			send(`{"type":"conversation.item.input_audio_transcription.failed","item_id":"u2","error":{"message":"private"}}`)
			send(`{"type":"response.done","response":{"id":"r2","status":"completed"}}`)
			for _, kind := range []string{"committed", "response.created", "transcript.done", "response.done"} {
				read(kind)
			}
			m, err = s.Messages(ctx, chat.ID, 100)
			sqltest.Require(t, err)
			if len(m) != 3 || m[2].Text != "保留回答" {
				t.Fatalf("failed ASR %+v", m)
			}
			if protocol != realtime.TokenPlanAudio {
				return
			}
			client.SetReadLimit(256 << 10)
			// A local echo, then a timeout on the next batch with no more
			// microphone frames. Upstream starts replying before its final ASR.
			audio := func(marker byte, samples int) string {
				return base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{marker}, 2*samples))
			}
			send(`{"type":"response.created","response":{"id":"playing"}}`)
			send(`{"type":"response.audio_transcript.delta","response_id":"playing","delta":"系统直接拒绝访问"}`)
			send(`{"type":"response.audio.delta","response_id":"playing","item_id":"a","output_index":0,"content_index":0,"delta":"` + audio(1, 48000) + `"}`)
			read("response.created")
			read("transcript.delta")
			read("output_audio.delta")
			write := func(s string) { sqltest.Require(t, client.Write(ctx, websocket.MessageText, []byte(s))) }
			write(`{"type":"sprout.playback","playing":true}`)
			for _, marker := range []byte{3, 7} {
				for range 5 {
					write(`{"type":"input_audio_buffer.append","audio":"` + audio(marker, 2400) + `"}`)
				}
			}
			expectUp("response.cancel")
			read("sprout.interrupt")
			for range 5 {
				expectUp(audio(7, 1600))
			}
			send(`{"type":"response.done","response":{"id":"playing","status":"cancelled"}}`)
			send(`{"type":"input_audio_buffer.speech_started","item_id":"leak"}`)
			send(`{"type":"input_audio_buffer.committed","item_id":"leak"}`)
			send(`{"type":"response.created","response":{"id":"false-turn"}}`)
			send(`{"type":"response.audio_transcript.delta","response_id":"false-turn","delta":"不要发布"}`)
			send(`{"type":"conversation.item.input_audio_transcription.completed","item_id":"leak","transcript":"系统直接。"}`)
			expectUp("response.cancel")
			send(`{"type":"response.audio_transcript.done","response_id":"false-turn","transcript":"迟到文字"}`)
			send(`{"type":"response.done","response":{"id":"false-turn","status":"completed"}}`)
			for _, kind := range []string{"response.done", "speech_started", "committed", "response.created", "transcript.delta", "sprout.interrupt", "response.done"} {
				read(kind)
			}
			_ = client.CloseNow()
			sqltest.Require(t, manager.Wait(ctx))
			m, err = s.Messages(ctx, chat.ID, 100)
			sqltest.Require(t, err)
			if len(m) != 4 || m[3].Text != "系统直接拒绝访问" {
				t.Fatalf("echo persisted after hangup %+v", m)
			}
		})
	}
}
