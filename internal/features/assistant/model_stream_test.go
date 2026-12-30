package assistant

import (
	toolspkg "github.com/dearsprout/sprout/internal/bootstrap/tools"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"

	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	inference "github.com/dearsprout/sprout/internal/adapters/model"

	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
)

type cancellingOutputStore struct {
	workStore
	cancel context.CancelFunc
}

func (s *cancellingOutputStore) ModelStreamEvent(ctx context.Context, w workdata.Work, e runagent.Event) error {
	if e.Kind == runagent.InferenceComplete && ctx.Err() != nil {
		return errors.New("cleanup used cancelled context")
	}
	if err := s.workStore.ModelStreamEvent(ctx, w, e); err != nil {
		return err
	}
	if e.Kind == runagent.TextDelta {
		s.cancel()
	}
	return nil
}

func TestModelOutputInferenceCleanupOnCancelledStream(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: "+`{"choices":[{"delta":{"content":"partial"}}]}`+"\n\n")
		w.(http.Flusher).Flush()
		cancel()
		<-r.Context().Done()
	}))
	defer server.Close()
	store := &cancellingOutputStore{cancel: cancel}
	run := newTestRuntime(store, inference.Config{Endpoint: server.URL, Model: "fake"}, nil, nil, nil, nil)
	work := workdata.Work{Submission: workdata.Submission{ID: "w", SessionID: "s", Kind: "chat", Text: "hello"}}
	err := run.execute(ctx, work)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error=%v", err)
	}
	events := store.streamEvents
	if len(events) != 2 || events[0].Kind != runagent.InferenceStarted || events[1].Kind != runagent.InferenceComplete {
		t.Fatalf("events=%+v", events)
	}
	if events[0].AttemptID == "" || events[0].AttemptID != events[1].AttemptID {
		t.Fatalf("attempt isolation=%+v", events)
	}
}

type intermediateBubble struct {
	round int
	text  string
}

type recordingBubbleStore struct {
	workStore
	intermediate []intermediateBubble
}

func (s *recordingBubbleStore) PublishIntermediateMessage(_ context.Context, _ workdata.Work, round int, text string) error {
	s.intermediate = append(s.intermediate, intermediateBubble{round: round, text: text})
	return nil
}

type scriptedModel struct {
	replies []runagent.Item
	index   int
}

func (m *scriptedModel) Complete(_ context.Context, _ llm.Request, _ llm.StreamSink) (llm.Response, error) {
	if m.index >= len(m.replies) {
		return llm.Response{}, errors.New("unexpected extra model round")
	}
	reply := m.replies[m.index]
	m.index++
	return llm.Response{Message: reply.Message}, nil
}

func TestIntermediateReplySplitsIntoSeparateBubbles(t *testing.T) {
	store := &recordingBubbleStore{}
	model := &scriptedModel{
		replies: []runagent.Item{
			runagent.Assistant("好，就这个。", []rttool.Call{
				rttool.Call{ToolCall: llm.ToolCall{Arguments: `{"paths":["goal"]}`, ID: "call-1", Name: "tool.load"}},
			}...),
			runagent.Text("model", "存好了，明天开始算。"),
		},
	}
	run := fixtureRuntime(store, model, nil, nil, toolspkg.New(store, nil, nil, nil, nil, nil), testAuthorizer(store))
	work := workdata.Work{Submission: workdata.Submission{ID: "w-bubbles", SessionID: "s-bubbles", Kind: "chat", Text: "每天走路半小时"}}
	if err := run.execute(t.Context(), work); err != nil {
		t.Fatalf("execute failed: %v", err)
	}
	if len(store.intermediate) != 1 || store.intermediate[0].round != 1 || store.intermediate[0].text != "好，就这个。" {
		t.Fatalf("unexpected intermediate bubbles: %+v", store.intermediate)
	}
	if store.result != "存好了，明天开始算。" {
		t.Fatalf("unexpected final bubble: %q", store.result)
	}
}
