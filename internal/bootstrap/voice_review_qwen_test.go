package bootstrap

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	inference "github.com/dearsprout/sprout/internal/adapters/model"
	"github.com/dearsprout/sprout/internal/bootstrap/settings"
	"github.com/dearsprout/sprout/internal/runtime/llm"
)

const voiceFlash = "qwen3.8-flash"

// The application client has no temperature or response_format fields.
// Scope the test-only options to marked requests to this exact endpoint.
type voiceRequestKey struct{}
type voiceTransport struct {
	endpoint       string
	next, fallback http.RoundTripper
}

func (v voiceTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Context().Value(voiceRequestKey{}) != true {
		return v.fallback.RoundTrip(r)
	}
	defer r.Body.Close()
	var body map[string]any
	if r.URL.String() != v.endpoint || r.Method != "POST" || json.NewDecoder(r.Body).Decode(&body) != nil ||
		body["model"] != voiceFlash || body["enable_thinking"] != false || body["tools"] != nil {
		return nil, errors.New("unexpected evaluation request")
	}
	body["temperature"] = 0
	body["response_format"] = map[string]string{"type": "json_object"}
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	req := r.Clone(r.Context())
	req.Body = io.NopCloser(bytes.NewReader(raw))
	req.GetBody = nil
	req.ContentLength = int64(len(raw))
	return v.next.RoundTrip(req)
}

// Token-by-token to reject duplicate or case-folded keys, extra fields,
// explanations, code fences and a second JSON value.
func voiceDecision(raw string) string {
	d := json.NewDecoder(strings.NewReader(raw))
	for _, want := range []any{json.Delim('{'), "decision"} {
		if token, err := d.Token(); err != nil || token != want {
			return ""
		}
	}
	var label string
	if d.Decode(&label) != nil || !slices.Contains([]string{"authorized", "refused", "unclear"}, label) {
		return ""
	}
	if token, err := d.Token(); err != nil || token != json.Delim('}') {
		return ""
	}
	if _, err := d.Token(); err != io.EOF {
		return ""
	}
	return label
}

func TestUserReviewJSON(t *testing.T) {
	for _, s := range []string{
		`{"decision":"authorized","decision":"refused"}`, `{"Decision":"authorized"}`,
		`{"decision":"authorized","score":1}`, `{"decision":"authorized"}{}`,
		`{"decision":"allow"}`, `{"decision":"authorized"} extra`, `{"decision":null}`,
	} {
		if voiceDecision(s) != "" {
			t.Errorf("accepted %s", s)
		}
	}
	for _, label := range []string{"authorized", "unclear", "refused"} {
		if voiceDecision(fmt.Sprintf(`{ "decision": %q }`, label)) != label {
			t.Errorf("rejected %s", label)
		}
	}
}

type voiceCapture func(*http.Request) (*http.Response, error)

func (f voiceCapture) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestUserReviewWireOptions(t *testing.T) {
	const endpoint = "https://voice-review.invalid/chat/completions"
	var wire struct {
		Temperature *float64              `json:"temperature"`
		Thinking    *bool                 `json:"enable_thinking"`
		Format      struct{ Type string } `json:"response_format"`
	}
	transport := voiceTransport{endpoint: endpoint, next: voiceCapture(func(r *http.Request) (*http.Response, error) {
		defer r.Body.Close()
		return nil, json.NewDecoder(r.Body).Decode(&wire)
	})}
	ctx := context.WithValue(t.Context(), voiceRequestKey{}, true)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint,
		strings.NewReader(`{"model":"qwen3.8-flash","enable_thinking":false}`))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = transport.RoundTrip(req); err != nil || wire.Temperature == nil || *wire.Temperature != 0 ||
		wire.Thinking == nil || *wire.Thinking || wire.Format.Type != "json_object" {
		t.Fatal("missing deterministic JSON request options")
	}
}

func qwenVoiceJudge(t *testing.T, split string) voiceJudge {
	options, err := settings.Load("", "", nil)
	if err != nil {
		t.Fatal("could not load application settings")
	}
	cfg := options.TextProviders["bailian_text"]
	u, err := url.Parse(cfg.Endpoint)
	if err != nil || u.Scheme != "https" || u.User != nil ||
		(u.Host != "token-plan.cn-beijing.maas.aliyuncs.com" && u.Host != "dashscope.aliyuncs.com") ||
		u.Path != "/compatible-mode/v1/chat/completions" || cfg.APIKey == "" || !slices.Contains(cfg.Models, voiceFlash) {
		t.Fatal("expected configured Bailian Flash chat provider")
	}
	name := "qwen.txt"
	if split == "dev" {
		name = "qwen-dev.txt"
	}
	prompt, err := os.ReadFile(voiceData + name)
	if err != nil {
		t.Fatal(err)
	}
	saved := http.DefaultTransport
	route := options.Route.EndpointTransport(u)
	http.DefaultTransport = voiceTransport{cfg.Endpoint, route, saved}
	t.Cleanup(func() { http.DefaultTransport = saved; route.CloseIdleConnections() })
	client := inference.New(cfg)
	return func(ctx context.Context, state string) (voiceObservation, error) {
		ctx, cancel := context.WithTimeout(context.WithValue(ctx, voiceRequestKey{}, true), 10*time.Second)
		defer cancel()
		response, err := client.Complete(ctx, llm.Request{
			System: string(prompt), Model: voiceFlash, Thinking: llm.ThinkingDisabled, MaxOutputTokens: 64,
			Messages: []llm.Message{llm.Text("user", state)},
		}, nil)
		if err != nil {
			return voiceObservation{}, err
		}
		label := voiceDecision(response.Message.Text())
		if response.Model != voiceFlash || response.StopReason != "end_turn" || label == "" || response.Message.Reasoning() != "" {
			return voiceObservation{Failure: "invalid_response"}, errors.New("invalid voice decision")
		}
		return voiceObservation{Decision: label}, nil
	}
}
