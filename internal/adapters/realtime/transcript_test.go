package realtime

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/coder/websocket"
	contract "github.com/dearsprout/sprout/internal/features/voice/contract"
)

type testBridge struct{ events []contract.Event }

func (b *testBridge) Prepare(context.Context, contract.Session) (contract.Context, error) {
	return contract.Context{}, nil
}
func (b *testBridge) Observe(_ context.Context, _ contract.Session, e contract.Event) error {
	b.events = append(b.events, e)
	return nil
}
func (b *testBridge) End(context.Context, contract.Session) error { return nil }
func TestTranscriptNormalizesStableIdentityAndCancel(t *testing.T) {
	bridge := &testBridge{}
	o := newTranscriptObserver(bridge, contract.Session{}, 3*time.Second)
	events := []string{
		`{"type":"input_audio_buffer.committed","item_id":"user1"}`,
		`{"type":"response.created","response":{"id":"r1"}}`,
		`{"type":"conversation.item.input_audio_transcription.completed","item_id":"user1","transcript":"查天气"}`,
		`{"type":"response.audio_transcript.delta","response_id":"r1","output_index":0,"delta":"我查"}`,
		`{"type":"response.audio_transcript.done","response_id":"r1","item_id":"provider-item","output_index":0,"transcript":"我查一下。"}`,
		`{"type":"response.done","response":{"id":"r1","status":"completed"}}`,
	}
	for _, raw := range events {
		v, err := decodeProviderEvent([]byte(raw))
		if err != nil {
			t.Fatal(err)
		}
		if err = o.provider(t.Context(), v.(providerEvent)); err != nil {
			t.Fatal(err)
		}
	}
	if o.userForResponse("r1") != "user1" {
		t.Fatal("lost actual user turn")
	}
	if err := o.client(t.Context(), clientFrame{Type: "response.cancel"}); err != nil {
		t.Fatal(err)
	}
	if len(bridge.events) != 5 || bridge.events[1].ItemID != bridge.events[2].ItemID || bridge.events[4].Type != "interrupt" || bridge.events[4].ResponseID != "r1" {
		t.Fatalf("events %+v", bridge.events)
	}
}

type toolExecutorFixture struct {
	calls   chan contract.ToolCall
	release chan struct{}
}

func (f *toolExecutorFixture) Execute(ctx context.Context, _ contract.Session, c contract.ToolCall) (contract.TaskResult, error) {
	select {
	case f.calls <- c:
	case <-ctx.Done():
		return contract.TaskResult{}, ctx.Err()
	}
	select {
	case <-f.release:
		return contract.TaskResult{WorkID: "work1", Status: "completed", Text: "找到结果", PublishedToChat: true}, nil
	case <-ctx.Done():
		return contract.TaskResult{}, ctx.Err()
	}
}
func TestVoiceFunctionRoundTripKeepsWireReadable(t *testing.T) {
	tools := []contract.Tool{{Name: "voice.delegate"}}
	if wireTools(tools, false)[0]["name"] != "voice__delegate" ||
		wireTools(tools, true)[0]["function"].(map[string]any)["name"] != "voice__delegate" {
		t.Fatal("unexpected function declaration")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	accepted := make(chan *websocket.Conn, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, e := websocket.Accept(w, r, nil)
		if e != nil {
			return
		}
		accepted <- c
	}))
	defer server.Close()
	upstream, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer upstream.CloseNow()
	peer := <-accepted
	defer peer.CloseNow()
	fixture := &toolExecutorFixture{calls: make(chan contract.ToolCall, 1), release: make(chan struct{})}
	idle := newMediaIdle(time.Now(), contract.ModeVAD, time.Minute, time.Minute)
	lane := &toolMedia{executor: fixture, upstream: upstream, idle: idle, writeMu: &sync.Mutex{}, queue: make(chan []contract.ToolCall, 8), pending: map[string][]contract.ToolCall{}, seen: map[string]bool{}}
	stopped := make(chan mediaOutcome, 1)
	go func() { stopped <- lane.run(ctx) }()
	e := providerEvent{Type: "response.function_call_arguments.done", ResponseID: "r", CallID: "tool1", Name: "voice__delegate", Arguments: `{"task":"查天气"}`}
	if err = lane.observe(e, "user1"); err != nil {
		t.Fatal(err)
	}
	if err = lane.observe(e, "user1"); err != nil {
		t.Fatal(err)
	}
	if err = lane.observe(providerEvent{Type: "response.done", Response: &providerResponse{ID: "r", Status: "completed"}}, ""); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-fixture.calls:
		if got.UserItemID != "user1" || got.Name != "voice.delegate" {
			t.Fatal(got)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	// New user speech remains live while the tool waits. Results cannot trigger audio over it.
	idle.observe("input_audio_buffer.speech_started", "", false)
	close(fixture.release)
	idle.observe("input_audio_buffer.speech_stopped", "", false)
	for i := range 2 {
		_, raw, err := peer.Read(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var frame map[string]any
		if json.Unmarshal(raw, &frame) != nil {
			t.Fatal(string(raw))
		}
		if i == 0 {
			item, ok := frame["item"].(map[string]any)
			if !ok || item["call_id"] != "tool1" || !strings.Contains(item["output"].(string), "找到结果") {
				t.Fatal(frame)
			}
		} else if frame["type"] != "response.create" {
			t.Fatal(frame)
		}
	}
	cancel()
	select {
	case <-stopped:
	case <-time.After(time.Second):
		t.Fatal("tool worker leaked")
	}
	if len(fixture.calls) != 0 {
		t.Fatal("duplicate tool call")
	}
}

func TestTranscriptDeadlineOnSilentWire(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		bridge := &testBridge{}
		o := newTranscriptObserver(bridge, contract.Session{}, 3*time.Second)
		events := func() []contract.Event {
			o.mu.Lock()
			defer o.mu.Unlock()
			return slices.Clone(bridge.events)
		}
		go o.wait(ctx)
		send := func(e providerEvent) {
			t.Helper()
			if err := o.provider(ctx, e); err != nil {
				t.Fatal(err)
			}
		}
		send(providerEvent{Type: "input_audio_buffer.committed", ItemID: "u"})
		send(providerEvent{Type: "response.created", Response: &providerResponse{ID: "r"}})
		send(providerEvent{Type: "response.output_audio_transcript.delta", Delta: "你"})
		time.Sleep(2 * time.Second)
		send(providerEvent{Type: "input_audio_buffer.committed", ItemID: "other"})
		send(providerEvent{Type: "response.output_audio_transcript.delta", ResponseID: "r", Delta: "好"})
		synctest.Wait()
		if got := events(); len(got) != 2 || got[1].UserItemID != "u" {
			t.Fatalf("lost response association %+v", got)
		}
		time.Sleep(time.Second)
		synctest.Wait()
		if got := events(); len(got) != 3 || got[2].Type != "user.timeout" || got[2].ItemID != "u" {
			t.Fatalf("no timeout %+v", got)
		}
		send(providerEvent{Type: "response.output_audio_transcript.done", ResponseID: "r", Transcript: "你好"})
		time.Sleep(5 * time.Second)
		synctest.Wait()
		if len(events()) != 4 {
			t.Fatal("duplicate timeout")
		}
	})
}
