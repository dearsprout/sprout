package assistant

import (
	"context"
	"errors"
	"testing"

	catalog "github.com/dearsprout/sprout/internal/bootstrap/roles"
	"github.com/dearsprout/sprout/internal/bootstrap/testdata/runtimetest"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/agent/observation"
	"github.com/dearsprout/sprout/internal/runtime/hook"
	"github.com/dearsprout/sprout/internal/runtime/llm"
)

func TestWorkModelRef(t *testing.T) {
	for _, tc := range []struct{ requested, bound, want string }{
		{"org/model", "p/org/model", "p/org/model"},
		{"", "p/chat", "p/chat"},
		{"chat", "p/chat", "p/chat"},
		{"q/worker", "p/chat", "q/worker"},
	} {
		if got := workModelRef(tc.requested, tc.bound); got != tc.want {
			t.Fatal(tc, got)
		}
	}
}

func TestAgentSelection(t *testing.T) {
	for _, tc := range []struct {
		w  workdata.Submission
		id string
	}{
		{workdata.Submission{Kind: "chat"}, "chat"}, {workdata.Submission{Kind: "chat", Scheduled: true}, "scheduled"},
		{workdata.Submission{Kind: "chat", DelegationContinuation: true, DelegationRecipientID: "root"}, "publication"},
		{workdata.Submission{Kind: "subagent", DelegationRole: workdata.DelegationBrowser}, "browser"},
		{workdata.Submission{Kind: "subagent"}, "subagent"}, {workdata.Submission{Kind: "feed"}, "feed"},
	} {
		if got := catalog.Key(workdata.Work{Submission: tc.w}); got != tc.id {
			t.Fatal(got, tc.id)
		}
	}
}

func TestVisualObservationRequiresBindingAndOutputReview(t *testing.T) {
	calls := 0
	m := feedAgentModel{complete: func(_ context.Context, req llm.Request) (agent.Item, error) {
		calls++
		if req.Model != "vision" || req.ToolChoice.Mode != "none" || len(req.Tools) != 0 {
			t.Fatal("wrong model or tools")
		}
		return agent.Text("model", "unreviewed"), nil
	}}
	observe := VisualObservation(runtimetest.New(m, nil).Run)
	request := observation.Task{Model: "other", Proposals: []llm.Tool{{Name: "example"}}}
	if _, err := observe(t.Context(), request); err == nil || calls != 0 {
		t.Fatal("unbound call reached provider")
	}
	def := Definition{Agent: agent.Agent{ID: "browser", Model: agent.Model{Ref: "vision"}, ReviewOutput: []agent.OutputReviewer{
		func(context.Context, agent.OutputReview) (hook.Decision, error) {
			return hook.Decision{Verdict: hook.Deny}, nil
		},
	}}}
	ctx := context.WithValue(t.Context(), boundAgent{}, def)
	got, err := observe(ctx, request)
	if !errors.Is(err, agent.ErrReview) || calls != 1 || got.Message.Text() != "" {
		t.Fatal("observation escaped review", err)
	}
}
