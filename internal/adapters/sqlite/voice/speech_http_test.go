package voice_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/speech"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	server "github.com/dearsprout/sprout/internal/transport/http"
)

type speechFixture struct{ spoken []string }

func (*speechFixture) Available() bool { return true }

func (p *speechFixture) Synthesize(_ context.Context, text string) ([]byte, error) {
	p.spoken = append(p.spoken, text)
	return []byte{1, 2, 3, 4}, nil
}

func TestSpeechSessionPipeline(t *testing.T) {
	s, ctx := sqltest.Database(t)
	chat, e := s.CreateSession(ctx, chatdata.SessionInput{Title: "voice"})
	sqltest.Require(t, e)
	other, e := s.CreateSession(ctx, chatdata.SessionInput{Title: "other"})
	sqltest.Require(t, e)
	provider := &speechFixture{}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"output":{"text":"voice test"}}`)
	}))
	defer upstream.Close()
	asr, err := speech.NewASR(speech.ASRConfig{Network: sqltest.Route(t), URL: upstream.URL, Protocol: speech.TokenPlanASR, APIKey: "test"})
	sqltest.Require(t, err)
	app := httptest.NewServer(server.New(s, server.Config{Speech: provider, ASR: asr, Models: []string{"test-model"}}))
	defer app.Close()
	call := func(method, path, ctype string, body []byte, want int) []byte {
		t.Helper()
		req, _ := http.NewRequest(method, app.URL+path, bytes.NewReader(body))
		req.Header.Set("Content-Type", ctype)
		resp, e := http.DefaultClient.Do(req)
		sqltest.Require(t, e)
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != want {
			t.Fatalf("%s: %d want%d %s", path, resp.StatusCode, want, raw)
		}
		return raw
	}
	base := "/api/v1/sessions/" + chat.ID
	raw := call("POST", base+"/speech/transcriptions", "application/octet-stream", make([]byte, 3200), 200)
	if !bytes.Contains(raw, []byte("voice test")) {
		t.Fatal(string(raw))
	}
	call("POST", base+"/speech/transcriptions", "application/octet-stream", []byte{1}, 400)
	message := []byte(`{"id":"voice-test-1","text":"voice test"}`)
	call("POST", base+"/messages", "application/json", message, 202)
	call("POST", base+"/messages", "application/json", message, 202)
	path := base + "/speech/replies/voice-test-1"
	call("GET", path+"/audio?part=0", "", nil, 409)
	call("GET", "/api/v1/sessions/"+other.ID+"/speech/replies/voice-test-1", "", nil, 404)
	w, e := s.Claim(ctx, "speech-test", time.Minute)
	sqltest.Require(t, e)
	sqltest.Require(t, s.Finish(ctx, w, strings.Repeat("语", 401), ""))
	raw = call("GET", path, "", nil, 200)
	var reply struct{ Parts int }
	sqltest.Require(t, json.Unmarshal(raw, &reply))
	if reply.Parts != 2 {
		t.Fatal(string(raw))
	}
	call("GET", path+"/audio?part=0", "", nil, 200)
	call("GET", path+"/audio?part=1", "", nil, 200)
	call("GET", path+"/audio?part=2", "", nil, 400)
	if len(provider.spoken) != 2 || len([]rune(provider.spoken[0])) != 400 || len([]rune(provider.spoken[1])) != 1 {
		t.Fatal("chunking")
	}
	messages, e := s.Messages(ctx, chat.ID, 10)
	sqltest.Require(t, e)
	if len(messages) != 2 {
		t.Fatal("duplicate submission")
	}
	// Deleted replies must not remain available through the voice projection.
	_, e = s.Pool.ExecContext(ctx, "UPDATE chat_events SET visibility='hidden' WHERE message_id=?1", messages[1].ID)
	sqltest.Require(t, e)
	call("GET", path, "", nil, 404)
	call("POST", base+"/messages", "application/json", []byte(`{"id":"voice-stop","text":"stop"}`), 202)
	call("POST", base+"/speech/replies/voice-stop/stop", "", nil, 200)
	raw = call("GET", base+"/speech/replies/voice-stop", "", nil, 200)
	if !bytes.Contains(raw, []byte("cancelled")) {
		t.Fatal(string(raw))
	}
}
