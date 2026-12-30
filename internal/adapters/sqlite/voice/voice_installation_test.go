package voice_test

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/dearsprout/sprout/internal/adapters/realtime"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	alarms "github.com/dearsprout/sprout/internal/features/alarms/contract"
	productvoice "github.com/dearsprout/sprout/internal/features/voice"
	contract "github.com/dearsprout/sprout/internal/features/voice/contract"
	server "github.com/dearsprout/sprout/internal/transport/http"
)

func TestVoiceHandoffBindsVerifiedInstallationAndRecognizedInput(t *testing.T) {
	s, ctx := sqltest.Database(t)
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	chat, err := s.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	const phone = "a0b1c2d3-e4f5-4678-9012-abcdef123456"
	key := [32]byte{1}
	_, err = s.RegisterIOSInstallation(ctx, phone, sha256.Sum256(key[:]), alarms.Authorized)
	sqltest.Require(t, err)
	// The realtime provider gets no installation metadata or direct command tool.
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer ws.CloseNow()
		_, raw, err := ws.Read(ctx)
		var update struct{ Session json.RawMessage }
		var session struct{ Tools []struct{ Name string } }
		if err != nil || json.Unmarshal(raw, &update) != nil || json.Unmarshal(update.Session, &session) != nil ||
			len(session.Tools) != 1 || session.Tools[0].Name != "voice__delegate" || strings.Contains(string(raw), phone) || r.Header.Get("X-Sprout-Installation-Token") != "" {
			t.Error("unexpected realtime tools or installation disclosure")
			return
		}
		for _, frame := range []string{
			`{"type":"session.updated","session":` + string(update.Session) + `}`,
			`{"type":"input_audio_buffer.committed","item_id":"u"}`,
			`{"type":"conversation.item.input_audio_transcription.completed","item_id":"u","transcript":"看看磁盘占用"}`,
			`{"type":"response.created","response":{"id":"r"}}`,
			`{"type":"response.function_call_arguments.done","response_id":"r","call_id":"fn","name":"voice__delegate","arguments":"{\"task\":\"交办摘要\"}"}`,
			`{"type":"response.done","response":{"id":"r","status":"completed"}}`,
		} {
			if err := ws.Write(ctx, websocket.MessageText, []byte(frame)); err != nil {
				return
			}
		}
		for {
			if _, _, err := ws.Read(ctx); err != nil {
				return
			}
		}
	}))
	defer upstream.Close()
	provider, err := realtime.NewRealtimeProvider(realtime.RealtimeConfig{URL: "ws" + strings.TrimPrefix(upstream.URL, "http"), Network: sqltest.Route(t), Protocol: "openai-realtime", Model: "fixture", InputTranscriptionModel: "asr"})
	sqltest.Require(t, err)
	manager := realtime.NewManager(ctx, provider, nil, nil)
	manager.SetSessionBridge(&productvoice.Service{Store: s, Documents: voiceDocuments{}})
	app := httptest.NewServer(server.New(s, server.Config{Voice: manager}))
	defer app.Close()
	base := app.URL + "/api/v1/sessions/" + chat.ID + "/voice/calls"
	admit := func(token string, want int) contract.StartResult {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, base, strings.NewReader(`{"id":"voice"}`))
		sqltest.Require(t, err)
		req.Header.Set("Content-Type", "application/json")
		if token != "" {
			req.Header.Set("X-Sprout-Installation-Id", phone)
			req.Header.Set("X-Sprout-Installation-Token", token)
		}
		res, err := app.Client().Do(req)
		sqltest.Require(t, err)
		defer res.Body.Close()
		if res.StatusCode != want {
			t.Fatalf("admission %d, want %d", res.StatusCode, want)
		}
		var out contract.StartResult
		if want == http.StatusCreated {
			sqltest.Require(t, json.NewDecoder(res.Body).Decode(&out))
		}
		return out
	}
	admit(base64.RawURLEncoding.EncodeToString(make([]byte, 32)), http.StatusUnauthorized)
	start := admit(base64.RawURLEncoding.EncodeToString(key[:]), http.StatusCreated)
	admit("", http.StatusConflict)
	client, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(base, "http")+"/voice/stream", &websocket.DialOptions{Subprotocols: []string{contract.Protocol, contract.TokenProtocolPrefix + start.MediaToken}})
	sqltest.Require(t, err)
	defer client.CloseNow()
	var id string
	for id == "" {
		select {
		case <-ctx.Done():
			t.Fatal("missing voice work")
		case <-time.After(10 * time.Millisecond):
		}
		sqltest.Require(t, s.Pool.QueryRowContext(ctx, "SELECT COALESCE(MAX(work_id),'') FROM voice_tasks WHERE call_id='voice'").Scan(&id))
	}
	_ = client.CloseNow()
	sqltest.Require(t, manager.Wait(ctx))
	work, err := s.WorkByID(ctx, chat.ID, id)
	sqltest.Require(t, err)
	if work.InstallationID != phone || !work.InteractiveChat() || work.VoiceCallID != "voice" {
		t.Fatal("lost installation or interactive scope")
	}
	check := func(want string) {
		t.Helper()
		snapshot, err := s.ReadConversation(ctx, work, false)
		got := ""
		if len(snapshot.Turns) > 0 {
			got = snapshot.Turns[len(snapshot.Turns)-1].Text
		}
		sqltest.Require(t, err)
		if got != want {
			t.Fatalf("review evidence %q, want %q", got, want)
		}
	}
	check("看看磁盘占用")
	messages, err := s.Messages(ctx, chat.ID, 20)
	sqltest.Require(t, err)
	if len(messages) != 1 || messages[0].Voice == nil {
		t.Fatal("unexpected transcript")
	}
	sqltest.Require(t, s.DeleteMessage(ctx, chat.ID, messages[0].ID))
	check("")
}
