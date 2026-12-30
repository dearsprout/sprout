package securitymodel

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	inference "github.com/dearsprout/sprout/internal/adapters/model"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	security "github.com/dearsprout/sprout/internal/security/review"
)

func TestQueueAndInferenceHaveIndependentBudgets(t *testing.T) {
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		entered <- struct{}{}
		select {
		case <-release:
		case <-r.Context().Done():
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"safe"},"finish_reason":"stop"}]}`)
	}))
	defer server.Close()
	cfg := security.ModelServiceConfig{Concurrency: 1, QueueCapacity: 1, Protocol: "chat_completions", BaseURL: server.URL, Model: "test"}
	s := New("test", cfg, nil, inference.New(inference.Config{Endpoint: server.URL + "/chat/completions", Model: "test"}))
	ctx := security.WithReviewCall(t.Context(), security.ReviewCall{Stage: "test", QueueTimeout: 20 * time.Millisecond, InferenceTimeout: time.Second})
	done := make(chan error, 1)
	go func() {
		_, err := s.Complete(ctx, llm.Request{ToolChoice: llm.ToolChoice{Mode: "none"}}, nil)
		done <- err
	}()
	<-entered
	_, err := s.Complete(ctx, llm.Request{ToolChoice: llm.ToolChoice{Mode: "none"}}, nil)
	if errorKind(err) != "queue_timeout" {
		t.Fatalf("want queue timeout, got %v", err)
	}
	close(release)
	if err = <-done; err != nil {
		t.Fatal(err)
	}
}
func TestInvalidDistributionsCannotGrant(t *testing.T) {
	for _, r := range []security.DecisionResult{{Answer: "allow", Probabilities: map[string]float64{"allow": .8}}, {Answer: "allow", Probabilities: map[string]float64{"allow": .2, "deny": .8}}, {Answer: "allow", Probabilities: map[string]float64{"allow": 1, "deny": 1}}} {
		if ValidateDecision(r, security.Labels("allow", "deny")) == nil {
			t.Fatal(r)
		}
	}
}
func TestExternalDecisionProtocolAndCancellation(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		got, err := io.ReadAll(r.Body)
		const want = `{"model":"fixed","questions":{"review":{"criteria":{"allow":null,"ask_user":null,"deny":null},"instructions":"policy","type":"choice"}},"state":"input"}`
		if err != nil || string(got) != want {
			t.Errorf("unexpected System One request: %s (%v)", got, err)
		}
		if r.Method != "POST" || r.URL.Path != "/v1/systemone" || r.Header.Get("Authorization") != "Bearer test" {
			t.Error("wrong binding")
		}
		fmt.Fprint(w, `{"model":"fixed","answers":{"review":{"type":"choice","choice":"allow","confidence":0.8,"probabilities":{"allow":0.9,"deny":0.1,"ask_user":0}}}}`)
	}))
	defer server.Close()
	s := DecisionAdapter{New("decision", security.ModelServiceConfig{Concurrency: 1, BaseURL: server.URL, APIKey: "test", Model: "fixed", Protocol: "systemone"}, nil, nil)}
	var observed []llm.Call
	s.Observer = func(c llm.Call) { observed = append(observed, c) }
	ctx := security.WithReviewCall(t.Context(), security.ReviewCall{Stage: "website_authorization", QueueTimeout: time.Second, InferenceTimeout: time.Second})
	result, err := s.Decide(ctx, "policy", "input", security.Labels("allow", "deny", "ask_user"))
	if len(observed) != 1 || observed[0].Category != "approval.website_authorization" || observed[0].Usage != (llm.Usage{}) || observed[0].Failed {
		t.Fatal(observed)
	}
	if err != nil || result.Answer != "allow" {
		t.Fatal(result, err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	_, err = s.Decide(cancelled, "policy", "input", security.Labels("allow", "deny", "ask_user"))
	if err == nil || calls.Load() != 1 {
		t.Fatal(err, calls.Load())
	}
}

func TestServiceTimingCarriesWorkScope(t *testing.T) {
	var logs bytes.Buffer
	s := New("fixture", security.ModelServiceConfig{Concurrency: 1}, slog.New(slog.NewJSONHandler(&logs, nil)), nil)
	ctx := security.WithIdentity(t.Context(), security.Scope{SessionID: "session-fixture", WorkID: "work-fixture", CallID: "call-fixture"})
	ctx = security.WithReviewCall(ctx, security.ReviewCall{Stage: "website_authorization", QueueTimeout: time.Second, InferenceTimeout: time.Second})
	if err := s.invoke(ctx, &llm.Usage{}, func(context.Context) error { return nil }); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"work-fixture", "session-fixture", "call-fixture", "inference_ms", "queue_ms"} {
		if !strings.Contains(logs.String(), want) {
			t.Fatal(logs.String())
		}
	}
}

func TestDecisionFailuresHaveSafeAuditReasons(t *testing.T) {
	for _, tc := range []struct {
		status       int
		body, reason string
	}{
		{0, "", "connection_refused"},
		{503, "PRIVATE", "http_503"},
		{200, `{"model":"PRIVATE"}`, "model_mismatch"},
		{200, `{"model":"fixed","answers":{"review":{"type":"choice","choice":"allow","probabilities":{"allow":1,"deny":null}}}}`, "invalid_decision"},
	} {
		t.Run(tc.reason, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				fmt.Fprint(w, tc.body)
			}))
			defer srv.Close()
			if tc.status == 0 {
				srv.Close()
			}
			var logs bytes.Buffer
			adapter := DecisionAdapter{New("test", security.ModelServiceConfig{Protocol: "systemone", Model: "fixed", BaseURL: srv.URL, APIKey: "PRIVATE", Concurrency: 1}, slog.New(slog.NewJSONHandler(&logs, nil)), nil)}
			ctx := security.WithReviewCall(t.Context(), security.ReviewCall{Stage: "approval", QueueTimeout: time.Second, InferenceTimeout: time.Second})
			_, err := adapter.Decide(ctx, "PRIVATE", "PRIVATE", security.Labels("allow", "deny"))
			if errorKind(err) != tc.reason || !strings.Contains(logs.String(), tc.reason) || strings.Contains(logs.String(), "PRIVATE") {
				t.Fatalf("unexpected error or audit: %v %s", err, logs.String())
			}
		})
	}
}

func TestDecisionOptionDescriptions(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got, err := io.ReadAll(r.Body)
		const want = `{"model":"fixed","questions":{"review":{"criteria":{"other":"anything else","storage":"disk space"},"instructions":"policy","type":"choice"}},"state":"input"}`
		if err != nil || string(got) != want {
			t.Errorf("unexpected System One request: %s (%v)", got, err)
		}
		fmt.Fprint(w, `{"model":"fixed","answers":{"review":{"type":"choice","choice":"storage","probabilities":{"storage":0.9,"other":0.1}}}}`)
	}))
	defer server.Close()
	s := DecisionAdapter{New("decision", security.ModelServiceConfig{Concurrency: 1, BaseURL: server.URL, Model: "fixed", Protocol: "systemone"}, nil, nil)}
	ctx := security.WithReviewCall(t.Context(), security.ReviewCall{Stage: "user_authorization", QueueTimeout: time.Second, InferenceTimeout: time.Second})
	_, err := s.Decide(ctx, "policy", "input", []security.DecisionOption{{Label: "storage", Description: "disk space"}, {Label: "other", Description: "anything else"}})
	if err != nil {
		t.Fatal(err)
	}
}

func TestTokenPlanChoice(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, err := io.ReadAll(r.Body)
		if err != nil || r.URL.Path != "/compatible-mode/v1/systemone" || r.Header.Get("Authorization") != "Bearer fixture" || !bytes.Contains(b, []byte(`"ask_user":"clarify"`)) {
			t.Error("invalid token plan choice request")
		}
		fmt.Fprint(w, `{"request_id":"example","latency_ms":130,"model":"decision-model","answers":{"review":{"type":"choice","choice":"ask_user","confidence":0.96,"probabilities":{"allow":0.03,"deny":0.01,"ask_user":0.96}}}}`)
	}))
	defer server.Close()
	client := DecisionAdapter{New("voice", security.ModelServiceConfig{Concurrency: 1, BaseURL: server.URL + "/compatible-mode/v1/", Model: "decision-model", Protocol: "systemone", APIKey: "fixture"}, nil, nil)}
	ctx := security.WithReviewCall(t.Context(), security.ReviewCall{Stage: "user_authorization", QueueTimeout: time.Second, InferenceTimeout: 5 * time.Second})
	options := security.Labels("allow", "deny", "ask_user")
	options[2].Description = "clarify"
	r, err := client.Decide(ctx, "rules", "synthetic", options)
	if err != nil || r.Answer != "ask_user" || r.Probabilities["allow"] != .03 {
		t.Fatal(r, err)
	}
}
