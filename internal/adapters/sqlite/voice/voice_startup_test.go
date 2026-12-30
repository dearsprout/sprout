package voice_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/dearsprout/sprout/internal/adapters/realtime"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	identitydata "github.com/dearsprout/sprout/internal/features/identity/contract"
	productvoice "github.com/dearsprout/sprout/internal/features/voice"
	contract "github.com/dearsprout/sprout/internal/features/voice/contract"
	"github.com/dearsprout/sprout/internal/shared/network"
	server "github.com/dearsprout/sprout/internal/transport/http"
)

type voiceTLSRoute struct {
	network.Route
	server *httptest.Server
}

func (r voiceTLSRoute) EndpointTransport(endpoint *url.URL) *http.Transport {
	transport := r.Route.EndpointTransport(endpoint)
	transport.TLSClientConfig = r.server.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
	return transport
}

type startupDocuments struct {
	ctx       context.Context
	connected <-chan struct{}
	reading   chan<- struct{}
}

func (d startupDocuments) ReadContextDocuments() (identitydata.PersonaMarkdown, error) {
	// A sequential implementation cannot pass this barrier in either order.
	d.reading <- struct{}{}
	select {
	case <-d.connected:
		return identitydata.PersonaMarkdown{Identity: "fixture-identity"}, nil
	case <-d.ctx.Done():
		return identitydata.PersonaMarkdown{}, d.ctx.Err()
	}
}

func TestVoiceStartupParallelDialAndDeferredSummary(t *testing.T) {
	store, ctx := sqltest.Database(t)
	ctx, cancel := context.WithTimeout(ctx, 9*time.Second)
	defer cancel()
	chat, err := store.CreateSession(ctx, chatdata.SessionInput{Title: "startup"})
	sqltest.Require(t, err)
	prior := contract.Session{SessionID: chat.ID, CallID: "prior"}
	sqltest.Require(t, store.BeginVoiceTranscript(ctx, prior, contract.Context{}))
	appendMessage := func(id, text string) {
		t.Helper()
		sqltest.Require(t, store.ApplyVoiceTranscript(ctx, prior, contract.Event{ID: id, Type: "user.final", ItemID: id, Text: text}))
	}
	for i := 1; i <= 14; i++ {
		appendMessage(fmt.Sprint(i), fmt.Sprintf("history-%02d", i))
	}
	connected, release := make(chan struct{}), make(chan struct{})
	reading := make(chan struct{}, 1)
	resumed := make(chan bool, 2)
	var once sync.Once
	frames := make(chan []byte, 8)
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-reading:
		case <-ctx.Done():
			return
		}
		resumed <- r.TLS.DidResume
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer ws.CloseNow()
		once.Do(func() { close(connected) })
		if ws.Write(ctx, websocket.MessageText, []byte(`{"type":"session.created"}`)) != nil {
			return
		}
		for {
			_, raw, err := ws.Read(ctx)
			if err != nil {
				return
			}
			select {
			case frames <- raw:
			case <-ctx.Done():
				return
			}
			var update struct {
				Type    string
				Session struct{ Instructions string }
			}
			if json.Unmarshal(raw, &update) != nil || update.Type != "session.update" {
				continue
			}
			// The final acknowledgement deliberately violates the detector contract.
			mode := "server_vad"
			if strings.Contains(update.Session.Instructions, "fixture-summary") && strings.Contains(update.Session.Instructions, "<published_chat>") {
				mode = "smart_turn"
			}
			reply := fmt.Sprintf(`{"type":"session.updated","session":{"modalities":["audio"],"output_audio_format":"pcm","turn_detection":{"type":%q,"threshold":0.6,"silence_duration_ms":1100}}}`, mode)
			if ws.Write(ctx, websocket.MessageText, []byte(reply)) != nil {
				return
			}
		}
	}))
	defer upstream.Close()
	provider, err := realtime.NewRealtimeProvider(realtime.RealtimeConfig{
		Network: voiceTLSRoute{sqltest.Route(t), upstream}, Protocol: realtime.TokenPlanAudio, Model: realtime.TokenPlanCallModel,
		URL: "wss" + strings.TrimPrefix(upstream.URL, "https"),
	})
	sqltest.Require(t, err)
	var calls atomic.Int32
	resetTerms, switchTerms := make(chan struct{}), make(chan struct{})
	service := &productvoice.Service{Store: store, Documents: startupDocuments{ctx, connected, reading}, Summarize: func(ctx context.Context, raw string) (string, error) {
		calls.Add(1)
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-release:
			return "fixture-summary", nil
		}
	}, TermGuidance: func(context.Context) (string, <-chan struct{}) {
		select {
		case <-resetTerms:
			select {
			case <-switchTerms:
				return "new-terms", nil
			default:
				return "", switchTerms
			}
		default:
			return "initial-terms", resetTerms
		}
	}}
	manager := realtime.NewManager(ctx, provider, nil, nil)
	manager.SetSessionBridge(service)
	app := httptest.NewServer(server.New(store, server.Config{Voice: manager}))
	defer app.Close()
	base := app.URL + "/api/v1/sessions/" + chat.ID + "/voice/calls"
	dial := func(id string) *websocket.Conn {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, "POST", base, strings.NewReader(fmt.Sprintf(`{"id":%q}`, id)))
		sqltest.Require(t, err)
		req.Header.Set("Content-Type", "application/json")
		resp, err := app.Client().Do(req)
		sqltest.Require(t, err)
		defer resp.Body.Close()
		if resp.StatusCode != 201 {
			t.Fatal(resp.StatusCode)
		}
		var admit contract.StartResult
		sqltest.Require(t, json.NewDecoder(resp.Body).Decode(&admit))
		socket, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(base, "http")+"/"+id+"/stream", &websocket.DialOptions{
			Subprotocols: []string{contract.Protocol, contract.TokenProtocolPrefix + admit.MediaToken},
		})
		sqltest.Require(t, err)
		t.Cleanup(func() { _ = socket.CloseNow() })
		return socket
	}
	start := time.Now()
	client := dial("startup")
	readState := func(want contract.Status) {
		t.Helper()
		_, raw, err := client.Read(ctx)
		sqltest.Require(t, err)
		var state struct{ Call contract.Call }
		sqltest.Require(t, json.Unmarshal(raw, &state))
		if state.Call.Status != want {
			t.Fatalf("want state %s, got %s", want, state.Call.Status)
		}
	}
	next := func(want string) string {
		t.Helper()
		select {
		case <-ctx.Done():
			t.Fatal("missing upstream frame", want)
		case raw := <-frames:
			var frame struct {
				Type    string
				Session struct {
					Instructions string
					Tools        []json.RawMessage
				}
			}
			sqltest.Require(t, json.Unmarshal(raw, &frame))
			if frame.Type != want {
				t.Fatalf("got %s, want %s", frame.Type, want)
			}
			if frame.Type == "session.update" && !strings.Contains(frame.Session.Instructions, "<published_chat>") &&
				(len(frame.Session.Tools) != 1 || !strings.Contains(string(frame.Session.Tools[0]), "voice__delegate")) {
				t.Fatal("missing native ASR tool")
			}
			return frame.Session.Instructions
		}
		return ""
	}
	readState(contract.Connecting)
	readState(contract.Active)
	t.Log("admit request to active", time.Since(start))
	initial := next("session.update")
	if strings.Contains(initial, "fixture-summary") || !strings.Contains(initial, "fixture-identity") || strings.Count(initial, "history-") != 12 ||
		!strings.Contains(initial, "</call_context>\n\ninitial-terms\n\n") {
		t.Fatal("unexpected opening context")
	}
	sqltest.Require(t, client.Write(ctx, websocket.MessageText, []byte(`{"type":"input_audio_buffer.append","audio":"AAAAAAAA"}`)))
	next("input_audio_buffer.append")
	appendMessage("published", "new-chat")
	sqltest.Require(t, store.EndVoiceTranscript(ctx, prior))
	if !strings.Contains(next("session.update"), "new-chat") {
		t.Fatal("missed chat while summary was blocked")
	}
	close(resetTerms)
	if reset := next("session.update"); strings.Contains(reset, "-terms") || strings.Count(reset, "new-chat") != 1 {
		t.Fatal("switching to default names lost chat or retained old terms")
	}
	close(switchTerms)
	if changed := next("session.update"); strings.Count(changed, "new-terms") != 1 || strings.Count(changed, "new-chat") != 1 {
		t.Fatal("missing live term update")
	}
	close(release)
	updated := next("session.update")
	if !strings.Contains(updated, "fixture-summary") || strings.Count(updated, "new-chat") != 1 || !strings.Contains(updated, "fixture-identity") ||
		strings.Count(updated, "new-terms") != 1 || strings.Contains(updated, "initial-terms") {
		t.Fatal("summary clobbered ongoing chat context")
	}
	readState(contract.Failed)
	_ = client.CloseNow()
	sqltest.Require(t, manager.Wait(ctx))
	start = time.Now()
	client = dial("redial")
	readState(contract.Connecting)
	readState(contract.Active)
	t.Log("redial request to active", time.Since(start))
	if <-resumed || !<-resumed {
		t.Fatal("unexpected TLS ticket reuse")
	}
	if !strings.Contains(next("session.update"), "fixture-summary") {
		t.Fatal("post-call summary not available on redial")
	}
	_ = client.CloseNow()
	sqltest.Require(t, manager.Wait(ctx))
	if calls.Load() != 2 {
		t.Fatalf("want one call refresh and one post-call refresh, got %d", calls.Load())
	}
}
