package assistant

import (
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	onboardingdata "github.com/dearsprout/sprout/internal/features/onboarding/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"

	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	inference "github.com/dearsprout/sprout/internal/adapters/model"
)

type onboardingFixture struct {
	workStore
	bubbles []string
	options []chatdata.QuickReplyOption
	handed  bool
}

func (s *onboardingFixture) FinishOnboarding(_ context.Context, _ workdata.Work, messages []string, options []chatdata.QuickReplyOption) error {
	s.bubbles, s.options = messages, options
	return nil
}
func (s *onboardingFixture) HandoffOnboardingTour(_ context.Context, _ workdata.Work) error {
	s.handed = true
	return nil
}

func TestOnboardingMainModelPrivateEnvelopeAndRecovery(t *testing.T) {
	calls := 0
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		var req struct {
			Model    string
			Messages []struct{ Role, Content string }
			Tools    []json.RawMessage
		}
		if err := decodeModelFixture(r.Body, &req); err != nil {
			t.Error(err)
		}
		if req.Model != "chosen-main" || len(req.Tools) != 0 || !strings.Contains(req.Messages[0].Content, "引导事件") || !strings.Contains(req.Messages[len(req.Messages)-1].Content, `"stage":"welcome"`) || !strings.Contains(req.Messages[len(req.Messages)-1].Content, `"capabilities":`) || !strings.Contains(req.Messages[len(req.Messages)-1].Content, `+08:00"`) {
			t.Errorf("unexpected root request %+v", req)
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"finish_reason": "stop", "message": map[string]any{"role": "assistant", "content": `{"messages":["你好！","想怎么称呼我？"],"quickReplies":[" 给你取个名字 ","聊聊天"]}`}}}})
	}))
	defer provider.Close()
	store := &onboardingFixture{}
	runtime := newTestRuntime(store, inference.Config{Endpoint: provider.URL, Model: "fallback", Models: []string{"fallback", "chosen-main"}}, nil, nil, nil, nil)
	work := workdata.Work{Submission: workdata.Submission{ID: "welcome", SessionID: "primary", Kind: "chat", Model: "chosen-main", OnboardingPhase: "welcome", Text: `{"locale":"zh-CN","timezone":"Asia/Shanghai"}`}}
	if err := runtime.execute(t.Context(), work); err != nil {
		t.Fatal(err)
	}
	if calls != 1 || len(store.bubbles) != 2 || len(store.options) != 2 || store.options[0].Text != "给你取个名字" || store.failure != "" {
		t.Fatal(calls, store.bubbles, store.failure)
	}
	if len(store.events) != 0 {
		t.Fatal("unexpected public onboarding events", store.events)
	}
	// A finished inference checkpoint resumes commit without another model call.
	work.Resume, _ = fixtureValue(store.last)
	if err := runtime.execute(t.Context(), work); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatal("model rerun after checkpoint", calls)
	}
}

func TestOnboardingPrepareWorkerDoesNotCallModel(t *testing.T) {
	store := &onboardingFixture{}
	runtime := newTestRuntime(store, inference.Config{Endpoint: "http://127.0.0.1:1", Model: "unreachable"}, nil, nil, nil, nil)
	work := workdata.Work{Submission: workdata.Submission{Kind: onboardingdata.OnboardingTourWorkKind, OnboardingPhase: "tour_prepare"}}
	if err := runtime.execute(t.Context(), work); err != nil {
		t.Fatal(err)
	}
	if !store.handed || len(store.events) != 0 || len(store.bubbles) != 0 {
		t.Fatal("worker did not remain private")
	}
}

func TestOnboardingInvalidOutputFailsWithoutMessages(t *testing.T) {
	for _, final := range []string{`hello`, `{"messages":null}`, `{"messages":[]}`, `{"messages":["bad\u0000text"]}`} {
		store := &onboardingFixture{}
		runtime := newTestRuntime(store, inference.Config{}, nil, nil, nil, nil)
		work := workdata.Work{Submission: workdata.Submission{Kind: "chat", OnboardingPhase: "welcome"}}
		cp := store.last
		cp.Final = final
		work.ID = "onboarding"
		work.Resume = cp.view()
		if err := runtime.execute(t.Context(), work); err != nil {
			t.Fatal(err)
		}
		if store.failure == "" || len(store.bubbles) != 0 {
			t.Fatal(final, store.failure, store.bubbles)
		}
	}
}

func TestOnboardingOptionalRepliesNeverBlockMessages(t *testing.T) {
	for _, raw := range []string{`null`, `{}`, `"one"`, `["one"]`, `["a"," a "]`, `["a","b\nc"]`, `[1,2]`, `["a","` + strings.Repeat("好", 121) + `"]`} {
		store := &onboardingFixture{}
		runtime := newTestRuntime(store, inference.Config{}, nil, nil, nil, nil)
		cp := store.last
		cp.Final = `{"messages":["你好"],"quickReplies":` + raw + `}`
		work := workdata.Work{Submission: workdata.Submission{ID: "welcome", Kind: "chat", OnboardingPhase: "welcome"}}
		work.Resume = cp.view()
		if err := runtime.execute(t.Context(), work); err != nil || store.failure != "" || len(store.bubbles) != 1 || len(store.options) != 0 {
			t.Fatal(raw, err, store.failure, store.bubbles, store.options)
		}
	}
	store := &onboardingFixture{}
	runtime := newTestRuntime(store, inference.Config{}, nil, nil, nil, nil)
	cp := store.last
	cp.Final = `{"messages":[],"quickReplies":["a","b"]}`
	work := workdata.Work{Submission: workdata.Submission{ID: "tour", Kind: "chat", OnboardingPhase: "tour_delivery"}}
	work.Resume = cp.view()
	if err := runtime.execute(t.Context(), work); err != nil || store.failure != "" || store.bubbles == nil || len(store.options) != 0 {
		t.Fatal(err, store.failure, store.bubbles, store.options)
	}
}
