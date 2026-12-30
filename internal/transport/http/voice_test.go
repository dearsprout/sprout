package http

import (
	contract "github.com/dearsprout/sprout/internal/features/voice/contract"

	recorderr "github.com/dearsprout/sprout/internal/shared/record"

	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"github.com/coder/websocket"
	"github.com/dearsprout/sprout/internal/adapters/realtime"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type voiceFixtureStore struct{ Store }

func (voiceFixtureStore) CheckVoiceSession(_ context.Context, id string) error {
	if id == "chat-1" || id == "chat-2" {
		return nil
	}
	return recorderr.ErrNotFound
}

func TestVoiceAdmissionPinsProviderAcrossSelectionChanges(t *testing.T) {
	requests := make(chan string, 3)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		model := r.URL.Query().Get("model")
		if r.URL.Path != "/"+model || r.Header.Get("Authorization") != "Bearer fixture-key-"+model {
			t.Error("media did not use the selected provider endpoint and credential")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.CloseNow()
		ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
		defer cancel()
		select {
		case requests <- model:
		case <-ctx.Done():
			return
		}
		_, raw, err := conn.Read(ctx)
		if err != nil {
			t.Error(err)
			return
		}
		var update struct{ Session json.RawMessage }
		if err := json.Unmarshal(raw, &update); err != nil {
			t.Error(err)
			return
		}
		if err := conn.Write(ctx, websocket.MessageText, []byte(`{"type":"session.updated","session":`+string(update.Session)+`}`)); err != nil {
			t.Error(err)
			return
		}
		_, _, _ = conn.Read(ctx)
	}))
	defer upstream.Close()
	provider := func(model string) *realtime.RealtimeProvider {
		t.Helper()
		result, err := realtime.NewRealtimeProvider(realtime.RealtimeConfig{Network: fixtureRoute(t),
			URL: voiceWSURL(upstream.URL + "/" + model), Model: model, APIKey: "fixture-key-" + model,
		})
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	modelA, modelB := provider("a"), provider("b")
	var selected atomic.Pointer[realtime.RealtimeProvider]
	selected.Store(modelA)
	var lookups atomic.Int32
	manager := realtime.NewManager(t.Context(), modelA, nil, func(context.Context) (*realtime.RealtimeProvider, error) {
		lookups.Add(1)
		return selected.Load(), nil
	})
	app := httptest.NewServer(newTestServer(voiceFixtureStore{}, Config{Voice: manager}))
	defer app.Close()
	const first = "/api/v1/sessions/chat-1/voice/calls"
	const second = "/api/v1/sessions/chat-2/voice/calls"
	const input = `{"id":"call"}`
	var admitted, replay, next contract.StartResult
	voiceRequest(t, app, "POST", first, input, 201, &admitted)
	selected.Store(modelB)
	voiceRequest(t, app, "POST", first, input, 200, &replay)
	if admitted.Call.ModelID != "a" || replay.Call != admitted.Call || replay.MediaToken != admitted.MediaToken || lookups.Load() != 1 {
		t.Fatalf("retry reselected the admitted call: %+v", replay.Call)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	dial := func(base string, start contract.StartResult, model string) *websocket.Conn {
		t.Helper()
		conn, _, err := websocket.Dial(ctx, voiceWSURL(app.URL+base+"/call/stream"), &websocket.DialOptions{
			Subprotocols: []string{contract.Protocol, contract.TokenProtocolPrefix + start.MediaToken},
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = conn.CloseNow() })
		if connecting := readVoiceState(t, ctx, conn, contract.Connecting); connecting.ModelID != model {
			t.Fatalf("connecting model = %q, want %q", connecting.ModelID, model)
		}
		if active := readVoiceState(t, ctx, conn, contract.Active); active.ModelID != model {
			t.Fatalf("active model = %q, want %q", active.ModelID, model)
		}
		select {
		case dialed := <-requests:
			if dialed != model {
				t.Fatalf("upstream model = %q, want %q", dialed, model)
			}
		case <-ctx.Done():
			t.Fatal("no upstream connection")
		}
		return conn
	}
	firstMedia := dial(first, replay, "a")
	voiceRequest(t, app, "POST", second, input, 201, &next)
	if next.Call.ModelID != "b" || lookups.Load() != 2 {
		t.Fatalf("new call did not use changed selection: %+v", next.Call)
	}
	secondMedia := dial(second, next, "b")
	for _, active := range []struct {
		base, model string
		conn        *websocket.Conn
	}{{first, "a", firstMedia}, {second, "b", secondMedia}} {
		voiceRequest(t, app, "POST", active.base+"/call/end", "", 200, nil)
		final := readVoiceState(t, ctx, active.conn, contract.Ended)
		if final.ModelID != active.model || final.Reason != "user_ended" {
			t.Fatalf("terminal model or reason changed: %+v", final)
		}
		if _, _, err := active.conn.Read(ctx); websocket.CloseStatus(err) != websocket.StatusNormalClosure {
			t.Fatalf("unexpected close status: %v", err)
		}
	}
	if err := manager.Wait(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestVoiceRelaysAudioAndControls(t *testing.T) {
	const providerKey = "local-fixture-key"
	inputAudio := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{1, 2}, 480))
	outputAudio := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{3, 4}, 480))
	providerFrames := make(chan string, 8)
	providerClosed := make(chan struct{}, 1)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("model") != "fixture-realtime" || r.Header.Get("Authorization") != "Bearer "+providerKey {
			t.Error("missing explicitly configured provider model or credential")
			http.Error(w, "fixture configuration", 400)
			return
		}
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer ws.CloseNow()
		defer func() { providerClosed <- struct{}{} }()
		ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
		defer cancel()
		_, raw, err := ws.Read(ctx)
		if err != nil {
			t.Error(err)
			return
		}
		var setup struct {
			Type    string          `json:"type"`
			Session json.RawMessage `json:"session"`
		}
		if json.Unmarshal(raw, &setup) != nil || setup.Type != "session.update" ||
			!strings.Contains(string(setup.Session), `"turn_detection":null`) ||
			!strings.Contains(string(setup.Session), `"voice":"marin"`) ||
			!strings.Contains(string(setup.Session), `"output_modalities":["audio"]`) {
			t.Errorf("unexpected realtime setup: %s", raw)
			return
		}
		if err := ws.Write(ctx, websocket.MessageText, []byte(`{"type":"session.updated","session":`+string(setup.Session)+`}`)); err != nil {
			t.Error(err)
			return
		}
		for {
			_, raw, err := ws.Read(ctx)
			if err != nil {
				return
			}
			var message struct{ Type, Audio string }
			if err := json.Unmarshal(raw, &message); err != nil {
				t.Error(err)
				return
			}
			providerFrames <- string(raw)
			var response string
			switch message.Type {
			case "input_audio_buffer.append":
				if message.Audio != inputAudio {
					t.Error("uplink audio bytes changed")
				}
				response = `{"type":"response.output_audio.delta","event_id":"evt_audio","response_id":"resp_one","item_id":"item_one","output_index":0,"content_index":0,"delta":` + fmt.Sprintf("%q", outputAudio) + `}`
			case "response.cancel":
				response = `{"type":"response.done","event_id":"evt_cancel","response":{"id":"resp_one","status":"cancelled","status_details":{"internal":"private-provider-value"}}}`
			case "conversation.item.truncate":
				response = `{"type":"conversation.item.truncated","event_id":"evt_trunc","item_id":"item_one","content_index":0,"audio_end_ms":10}`
			}
			if response != "" {
				if err := ws.Write(ctx, websocket.MessageText, []byte(response)); err != nil {
					return
				}
			}
		}
	}))
	defer upstream.Close()
	provider, err := realtime.NewRealtimeProvider(realtime.RealtimeConfig{Network: fixtureRoute(t), URL: voiceWSURL(upstream.URL), Model: "fixture-realtime", APIKey: providerKey, Voice: "alloy"})
	if err != nil {
		t.Fatal(err)
	}
	app := httptest.NewServer(newTestServer(voiceFixtureStore{}, Config{Voice: realtime.NewManager(t.Context(), provider, func(context.Context) string { return "marin" }, nil)}))
	defer app.Close()
	const base = "/api/v1/sessions/chat-1/voice/calls"
	var caps contract.Capabilities
	voiceRequest(t, app, "GET", "/api/v1/voice/capabilities", "", 200, &caps)
	if !caps.Available || caps.SampleRate != 24000 || caps.Channels != 1 || caps.Protocol != contract.Protocol {
		t.Fatalf("capabilities: %+v", caps)
	}
	voiceRequest(t, app, "POST", "/api/v1/sessions/absent/voice/calls", `{}`, 404, nil)
	var created, retry contract.StartResult
	voiceRequest(t, app, "POST", base, `{"id":"call-1","mode":"manual"}`, 201, &created)
	voiceRequest(t, app, "POST", base, `{"id":"call-1","mode":"manual"}`, 200, &retry)
	if created.MediaToken == "" || retry.MediaToken != created.MediaToken || created.Call.Status != contract.WaitingForMedia {
		t.Fatalf("unstable call admission: %+v", created.Call)
	}
	voiceRequest(t, app, "POST", base, `{"id":"call-2"}`, 409, nil)
	voiceRequest(t, app, "GET", "/api/v1/sessions/chat-2/voice/calls/call-1", "", 404, nil)
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	streamURL := voiceWSURL(app.URL + base + "/call-1/stream")
	dial := func(address, token, origin string, status int) *websocket.Conn {
		t.Helper()
		opts := &websocket.DialOptions{Subprotocols: []string{contract.Protocol, contract.TokenProtocolPrefix + token}, HTTPHeader: make(http.Header)}
		if origin != "" {
			opts.HTTPHeader.Set("Origin", origin)
		}
		connection, res, err := websocket.Dial(ctx, address, opts)
		if status != 101 {
			if connection != nil || err == nil || res == nil || res.StatusCode != status {
				t.Fatalf("WS wrong rejection status, want %d: %v, %v", status, res, err)
			}
			if res.Body != nil {
				_ = res.Body.Close()
			}
			return nil
		}
		if err != nil {
			t.Fatal(err)
		}
		if connection.Subprotocol() != contract.Protocol {
			t.Fatal("unexpected accepted subprotocol")
		}
		return connection
	}
	dial(streamURL, strings.Repeat("X", 43), "", 401)
	dial(streamURL, created.MediaToken, "http://unrelated.example", 403)
	dial(strings.Replace(streamURL, "chat-1", "chat-2", 1), created.MediaToken, "", 404)
	client := dial(streamURL, created.MediaToken, app.URL, 101)
	defer client.CloseNow()
	readVoiceFrame(t, ctx, client, `"status":"connecting"`)
	readVoiceFrame(t, ctx, client, `"status":"active"`)
	dial(streamURL, created.MediaToken, "", 409)
	write := func(data string) {
		t.Helper()
		if err := client.Write(ctx, websocket.MessageText, []byte(data)); err != nil {
			t.Fatal(err)
		}
	}
	write(`{"type":"session.update","session":{"instructions":"blocked"}}`)
	if raw := readVoiceFrame(t, ctx, client, `"code":"invalid_client_frame"`); !strings.Contains(raw, `"error":"`) {
		t.Fatal("missing voice error text")
	}
	write(`{"type":"input_audio_buffer.append","audio":` + fmt.Sprintf("%q", inputAudio) + `}`)
	audio := readVoiceFrame(t, ctx, client, `"type":"response.output_audio.delta"`)
	if !strings.Contains(audio, outputAudio) || !strings.Contains(audio, `"itemId":"item_one"`) ||
		!strings.Contains(audio, `"responseId":"resp_one"`) || !strings.Contains(audio, `"contentIndex":0`) {
		t.Fatal("downlink audio or IDs changed")
	}
	write(`{"type":"input_audio_buffer.commit"}`)
	write(`{"type":"response.create"}`)
	write(`{"type":"response.cancel","responseId":"resp_one"}`)
	if canceled := readVoiceFrame(t, ctx, client, `"status":"cancelled"`); strings.Contains(canceled, "private-provider-value") {
		t.Fatal("forwarded unseen provider internals")
	}
	write(`{"type":"conversation.item.truncate","itemId":"item_one","contentIndex":0,"audioEndMs":10}`)
	readVoiceFrame(t, ctx, client, `"type":"conversation.item.truncated"`)
	write(`{"type":"input_audio_buffer.clear"}`)
	for _, expect := range []string{"input_audio_buffer.append", "input_audio_buffer.commit", "response.create", "response.cancel", "conversation.item.truncate", "input_audio_buffer.clear"} {
		select {
		case data := <-providerFrames:
			if expect == "conversation.item.truncate" && (!strings.Contains(data, `"audio_end_ms":10`) || strings.Contains(data, "audioEndMs")) {
				t.Fatal("provider protocol changed")
			}
			if !strings.Contains(data, `"type":"`+expect+`"`) {
				t.Fatalf("expected %s", expect)
			}
		case <-ctx.Done():
			t.Fatalf("provider did not receive %s", expect)
		}
	}
	var ended, again contract.Call
	voiceRequest(t, app, "POST", base+"/call-1/end", "", 200, &ended)
	voiceRequest(t, app, "POST", base+"/call-1/end", "", 200, &again)
	if ended.Status != contract.Ended || ended.Reason != "user_ended" || ended.Revision != again.Revision || ended.EndedAt == nil {
		t.Fatalf("hangup: %+v / %+v", ended, again)
	}
	select {
	case <-providerClosed:
	case <-ctx.Done():
		t.Fatal("hangup did not release the provider socket")
	}
	final := readVoiceState(t, ctx, client, contract.Ended)
	if !sameVoiceState(ended, final) {
		t.Fatalf("final media frame = %+v, hangup = %+v", final, ended)
	}
	if _, _, err := client.Read(ctx); websocket.CloseStatus(err) != websocket.StatusNormalClosure {
		t.Fatalf("hangup did not send a normal close: %v", err)
	}
}

func TestVoiceHandshakeRejectionsPreserveTicket(t *testing.T) {
	upstream := httptest.NewServer(http.NotFoundHandler())
	defer upstream.Close()
	provider, err := realtime.NewRealtimeProvider(realtime.RealtimeConfig{Network: fixtureRoute(t), URL: voiceWSURL(upstream.URL), Model: "fixture"})
	if err != nil {
		t.Fatal(err)
	}
	manager := realtime.NewManager(t.Context(), provider, nil, nil)
	handler := newTestServer(voiceFixtureStore{}, Config{Voice: manager})
	app := httptest.NewServer(handler)
	defer app.Close()
	const base = "/api/v1/sessions/chat-1/voice/calls"
	const stream = base + "/handshake/stream"
	var initial contract.StartResult
	voiceRequest(t, app, "POST", base, `{"id":"handshake"}`, 201, &initial)
	protocols := []string{contract.Protocol, contract.TokenProtocolPrefix + initial.MediaToken}
	request := func() *http.Request {
		r := httptest.NewRequest(http.MethodGet, app.URL+stream, nil).WithContext(t.Context())
		r.Header.Set("Upgrade", "websocket")
		r.Header.Set("Connection", "Upgrade")
		r.Header.Set("Sec-WebSocket-Version", "13")
		r.Header.Set("Sec-WebSocket-Key", "dGhlIHNhbXBsZSBub25jZQ==")
		r.Header.Set("Sec-WebSocket-Protocol", strings.Join(protocols, ", "))
		return r
	}
	cases := []struct {
		name   string
		want   int
		update func(http.Header)
	}{
		{"no connection upgrade", http.StatusUpgradeRequired, func(h http.Header) { h.Del("Connection") }},
		{"bad version", http.StatusBadRequest, func(h http.Header) { h.Set("Sec-WebSocket-Version", "12") }},
		{"duplicate version", http.StatusBadRequest, func(h http.Header) { h.Add("Sec-WebSocket-Version", "13") }},
		{"bad key", http.StatusBadRequest, func(h http.Header) { h.Set("Sec-WebSocket-Key", "invalid") }},
		{"duplicate key", http.StatusBadRequest, func(h http.Header) { h.Add("Sec-WebSocket-Key", "dGhlIHNhbXBsZSBub25jZQ==") }},
		{"wrong origin", http.StatusForbidden, func(h http.Header) { h.Set("Origin", "https://unrelated.invalid") }},
		{"duplicate origin", http.StatusForbidden, func(h http.Header) { h.Set("Origin", app.URL); h.Add("Origin", app.URL) }},
		{"duplicate protocol", http.StatusUnauthorized, func(h http.Header) { h.Add("Sec-WebSocket-Protocol", contract.Protocol) }},
		{"no hijacker", http.StatusNotImplemented, func(http.Header) {}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := request()
			tc.update(r.Header)
			recorder := httptest.NewRecorder()
			handler.ServeHTTP(recorder, r)
			if recorder.Code != tc.want {
				t.Fatalf("rejection = %d, want %d", recorder.Code, tc.want)
			}
			var retry contract.StartResult
			voiceRequest(t, app, "POST", base, `{"id":"handshake"}`, 200, &retry)
			if retry.MediaToken != initial.MediaToken || retry.Call.Status != contract.WaitingForMedia ||
				retry.Call.Revision != initial.Call.Revision {
				t.Fatalf("rejected handshake consumed or changed admission: %+v", retry.Call)
			}
		})
	}
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	connection, _, err := websocket.Dial(ctx, voiceWSURL(app.URL+stream), &websocket.DialOptions{Subprotocols: protocols})
	if err != nil {
		t.Fatal(err)
	}
	defer connection.CloseNow()
	readVoiceFrame(t, ctx, connection, `"status":"connecting"`)
	readVoiceFrame(t, ctx, connection, `"code":"provider_unavailable"`)
	final := readVoiceState(t, ctx, connection, contract.Failed)
	if final.Reason != "provider_unavailable" {
		t.Fatalf("final setup failure = %+v", final)
	}
	if _, _, err := connection.Read(ctx); websocket.CloseStatus(err) != websocket.StatusInternalError {
		t.Fatalf("upstream failure did not send a terminal close: %v", err)
	}
}

func TestVoiceHangupBeforeStartPreemptsOnlyItsOwnSession(t *testing.T) {
	provider, err := realtime.NewRealtimeProvider(realtime.RealtimeConfig{Network: fixtureRoute(t), URL: "ws://127.0.0.1:1", Model: "fixture"})
	if err != nil {
		t.Fatal(err)
	}
	app := httptest.NewServer(newTestServer(voiceFixtureStore{}, Config{Voice: realtime.NewManager(t.Context(), provider, nil, nil)}))
	defer app.Close()
	const base = "/api/v1/sessions/chat-1/voice/calls"
	const second = "/api/v1/sessions/chat-2/voice/calls"
	var ended, repeat contract.Call
	voiceRequest(t, app, "POST", "/api/v1/sessions/absent/voice/calls/reordered/end", "", 404, nil)
	voiceRequest(t, app, "POST", base+"/reordered/end", "", 200, &ended)
	voiceRequest(t, app, "GET", base+"/reordered", "", 200, &repeat)
	if ended.Status != contract.Ended || ended.Reason != "ended_before_start" || !sameVoiceState(ended, repeat) {
		t.Fatalf("early end = %+v / %+v", ended, repeat)
	}
	var late, other contract.StartResult
	voiceRequest(t, app, "POST", base, `{"id":"reordered","mode":"manual"}`, 200, &late)
	voiceRequest(t, app, "POST", second, `{"id":"reordered"}`, 201, &other)
	if !sameVoiceState(ended, late.Call) || late.MediaToken != "" || other.MediaToken == "" || other.Call.Status != contract.WaitingForMedia {
		t.Fatalf("early end admitted late start or leaked across sessions: %+v / %+v", late.Call, other.Call)
	}
}

func sameVoiceState(a, b contract.Call) bool {
	return a.ID == b.ID && a.SessionID == b.SessionID && a.Status == b.Status && a.Reason == b.Reason &&
		a.Revision == b.Revision && a.EndedAt != nil && b.EndedAt != nil && a.EndedAt.Equal(*b.EndedAt)
}

func TestVoiceEarlyFramesAndTerminalAfterActivation(t *testing.T) {
	for _, stop := range []string{"provider_disconnected", "service_stopping", "user_ended"} {
		t.Run(stop, func(t *testing.T) {
			allowSetup := make(chan struct{})
			dropProvider := make(chan struct{})
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				conn, err := websocket.Accept(w, r, nil)
				if err != nil {
					t.Error(err)
					return
				}
				defer conn.CloseNow()
				ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
				defer cancel()
				_, raw, err := conn.Read(ctx)
				if err != nil {
					t.Error(err)
					return
				}
				var update struct{ Session json.RawMessage }
				if err := json.Unmarshal(raw, &update); err != nil {
					t.Error(err)
					return
				}
				select {
				case <-allowSetup:
				case <-ctx.Done():
					return
				}
				if err := conn.Write(ctx, websocket.MessageText, []byte(`{"type":"session.updated","session":`+string(update.Session)+`}`)); err != nil {
					t.Error(err)
					return
				}
				if stop != "provider_disconnected" {
					_, _, _ = conn.Read(ctx)
					return
				}
				select {
				case <-dropProvider:
				case <-ctx.Done():
				}
			}))
			defer upstream.Close()
			provider, err := realtime.NewRealtimeProvider(realtime.RealtimeConfig{Network: fixtureRoute(t), URL: voiceWSURL(upstream.URL), Model: "fixture"})
			if err != nil {
				t.Fatal(err)
			}
			lifetime, stopService := context.WithCancel(t.Context())
			defer stopService()
			manager := realtime.NewManager(lifetime, provider, nil, nil)
			app := httptest.NewServer(newTestServer(voiceFixtureStore{}, Config{Voice: manager}))
			defer app.Close()
			const base = "/api/v1/sessions/chat-1/voice/calls"
			var start contract.StartResult
			voiceRequest(t, app, "POST", base, `{"id":"terminal"}`, 201, &start)
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			client, _, err := websocket.Dial(ctx, voiceWSURL(app.URL+base+"/terminal/stream"), &websocket.DialOptions{
				Subprotocols: []string{contract.Protocol, contract.TokenProtocolPrefix + start.MediaToken},
			})
			if err != nil {
				t.Fatal(err)
			}
			defer client.CloseNow()
			readVoiceState(t, ctx, client, contract.Connecting)
			for range 4 {
				if err := client.Write(ctx, websocket.MessageText, []byte(`{"type":"input_audio_buffer.clear"}`)); err != nil {
					t.Fatal(err)
				}
			}
			if err := client.Write(ctx, websocket.MessageText, []byte(`{"type":"unsupported"}`)); err != nil {
				t.Fatal(err)
			}
			readVoiceFrame(t, ctx, client, `"code":"call_not_active"`)
			readVoiceFrame(t, ctx, client, `"code":"invalid_client_frame"`)
			close(allowSetup)
			readVoiceState(t, ctx, client, contract.Active)
			status, closeCode := contract.Failed, websocket.StatusInternalError
			switch stop {
			case "service_stopping":
				stopService()
				status, closeCode = contract.Ended, websocket.StatusGoingAway
			case "user_ended":
				voiceRequest(t, app, "POST", base+"/terminal/end", "", 200, nil)
				// This peer does not read or acknowledge the close before the
				// server has released both sides of the media bridge.
				if err := manager.Wait(ctx); err != nil {
					t.Fatalf("silent peer prevented bounded shutdown: %v", err)
				}
				status, closeCode = contract.Ended, websocket.StatusNormalClosure
			default:
				close(dropProvider)
			}
			final := readVoiceState(t, ctx, client, status)
			if final.Reason != stop {
				t.Fatalf("unexpected terminal media frame: %+v", final)
			}
			if _, _, err := client.Read(ctx); websocket.CloseStatus(err) != closeCode {
				t.Fatalf("unexpected end of media: %v", err)
			}
			var persisted contract.Call
			voiceRequest(t, app, "GET", base+"/terminal", "", 200, &persisted)
			if !sameVoiceState(final, persisted) {
				t.Fatalf("terminal media frame = %+v, GET = %+v", final, persisted)
			}
			if err := manager.Wait(ctx); err != nil {
				t.Fatalf("media did not drain: %v", err)
			}
		})
	}
}

func readVoiceState(t *testing.T, ctx context.Context, client *websocket.Conn, status contract.Status) contract.Call {
	t.Helper()
	data := readVoiceFrame(t, ctx, client, `"status":"`+string(status)+`"`)
	var frame struct {
		Type string
		Call contract.Call
	}
	if err := json.Unmarshal([]byte(data), &frame); err != nil || frame.Type != "call.state" {
		t.Fatalf("invalid call state %q: %v", data, err)
	}
	return frame.Call
}

func TestVoiceDisconnectDuringSetupAndUnconfigured(t *testing.T) {
	disabled := httptest.NewServer(newTestServer(voiceFixtureStore{}, Config{}))
	defer disabled.Close()
	var caps contract.Capabilities
	voiceRequest(t, disabled, "GET", "/api/v1/voice/capabilities", "", 200, &caps)
	if caps.Available {
		t.Fatal("unconfigured voice reported available")
	}
	const base = "/api/v1/sessions/chat-1/voice/calls"
	voiceRequest(t, disabled, "POST", base, `{}`, 503, nil)
	setup := make(chan struct{}, 1)
	closed := make(chan struct{}, 1)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer ws.CloseNow()
		ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
		defer cancel()
		if _, _, err := ws.Read(ctx); err != nil {
			t.Error(err)
			return
		}
		setup <- struct{}{}
		_, _, err = ws.Read(ctx)
		if err != nil && ctx.Err() == nil {
			closed <- struct{}{}
		}
	}))
	defer upstream.Close()
	provider, err := realtime.NewRealtimeProvider(realtime.RealtimeConfig{Network: fixtureRoute(t), URL: voiceWSURL(upstream.URL), Model: "fixture"})
	if err != nil {
		t.Fatal(err)
	}
	app := httptest.NewServer(newTestServer(voiceFixtureStore{}, Config{Voice: realtime.NewManager(t.Context(), provider, nil, nil)}))
	defer app.Close()
	var admit contract.StartResult
	voiceRequest(t, app, "POST", base, `{"id":"dial"}`, 201, &admit)
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	client, _, err := websocket.Dial(ctx, voiceWSURL(app.URL+base+"/dial/stream"), &websocket.DialOptions{
		Subprotocols: []string{contract.Protocol, contract.TokenProtocolPrefix + admit.MediaToken},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer client.CloseNow()
	readVoiceFrame(t, ctx, client, `"status":"connecting"`)
	select {
	case <-setup:
	case <-ctx.Done():
		t.Fatal("provider setup did not start")
	}
	_ = client.CloseNow()
	select {
	case <-closed:
	case <-ctx.Done():
		t.Fatal("client disconnect did not cancel upstream setup")
	}
	for ctx.Err() == nil {
		var call contract.Call
		voiceRequest(t, app, "GET", base+"/dial", "", 200, &call)
		if call.Status == contract.Ended && call.Reason == "client_disconnected" {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("disconnected call did not settle")
}

func voiceWSURL(httpURL string) string { return "ws" + strings.TrimPrefix(httpURL, "http") }

func voiceRequest(t *testing.T, app *httptest.Server, method, path, body string, status int, target any) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, app.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := app.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != status {
		out, _ := io.ReadAll(res.Body)
		t.Fatalf("%s %s: received %d, want %d: %s", method, path, res.StatusCode, status, out)
	}
	if target != nil {
		if err := json.NewDecoder(res.Body).Decode(target); err != nil {
			t.Fatal(err)
		}
	}
}

func readVoiceFrame(t *testing.T, ctx context.Context, client *websocket.Conn, expect string) string {
	t.Helper()
	kind, data, err := client.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if kind != websocket.MessageText || !strings.Contains(string(data), expect) {
		t.Fatalf("expected %s, got %s", expect, data)
	}
	return string(data)
}
