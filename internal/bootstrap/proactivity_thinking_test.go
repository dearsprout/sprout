package bootstrap

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	inference "github.com/dearsprout/sprout/internal/adapters/model"
	"github.com/dearsprout/sprout/internal/features/proactivity/observer"
	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/agent/observation"
	"github.com/dearsprout/sprout/internal/runtime/engine/builtin"
	"github.com/dearsprout/sprout/internal/runtime/engine/dispatch"
	"github.com/dearsprout/sprout/internal/runtime/llm"
)

func TestProactivityThinkingOnWire(t *testing.T) {
	requests := make(chan any, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		requests <- body["enable_thinking"]
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"{}"},"finish_reason":"stop"}]}`))
	}))
	defer server.Close()
	client, err := llm.NewClient(inference.Registrations(map[string]inference.Config{"p": {Endpoint: server.URL + "/v1", Model: "fixture", Models: []string{"auto"}}}))
	if err != nil {
		t.Fatal(err)
	}
	runner := builtin.NewRunner(builtin.Deps{LLM: client, Models: client})
	entry := dispatch.Entry(map[string]agent.Engine{"builtin": runner}, func(string) string { return "builtin" }, nil)
	service := observer.Service{Observe: func(ctx context.Context, role string, task observation.Task) (llm.Response, error) {
		a, in := observation.Blueprint(agent.Agent{ID: role, Model: agent.Model{Runtime: "builtin", Ref: "p/" + task.Model, Thinking: llm.ThinkingEnabled}}, task)
		res, err := entry(ctx, &a, in, nil)
		if err != nil {
			return llm.Response{}, err
		}
		return llm.Response{Message: res.Final[0].Message}, nil
	}}
	for stage, want := range map[string]bool{
		"local-query": false, "local-user": true, "local-goals": true, "capability-query": false, "capability-read": false,
		"research-select": false, "public-summary": false, "prepare": true, "select": true, "idea-prepare": true,
		"idea-review": true, "idea-repair": true, "idea-maintenance": true, "idea-maintenance-review": true, "delivery": true, "delivery-review": true,
	} {
		ctx := llm.WithCategory(t.Context(), "proactivity."+stage)
		for _, model := range []string{"fixture", "auto"} {
			var expected any = want
			if !want && model == "auto" {
				expected = nil // The model cannot disable thinking. Omit the parameter.
			}
			if _, _, _, _, err := service.ObserveJSON(ctx, model, "test", struct{}{}); err != nil {
				t.Fatal(stage, err)
			}
			if got := <-requests; got != expected {
				t.Errorf("%s/%s thinking = %v", stage, model, got)
			}
			if err := service.GenerateJSON(ctx, model, "test", struct{}{}, &struct{}{}); err != nil {
				t.Fatal(stage, err)
			}
			if got := <-requests; got != expected {
				t.Errorf("%s/%s thinking = %v", stage, model, got)
			}
		}
	}
}
