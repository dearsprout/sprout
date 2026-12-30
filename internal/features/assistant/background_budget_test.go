package assistant

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	inference "github.com/dearsprout/sprout/internal/adapters/model"
	"github.com/dearsprout/sprout/internal/bootstrap/testdata/runtimetest"
	"github.com/dearsprout/sprout/internal/features/proactivity/observer"
	assistantdata "github.com/dearsprout/sprout/internal/features/roles/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/agent/observation"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/runtime/llm/llmtest"
)

func TestBoundedModelJSONHonorsStageAndParentCancellation(t *testing.T) {
	for _, parentFirst := range []bool{false, true} {
		t.Run(map[bool]string{false: "stage", true: "parent"}[parentFirst], func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.Copy(io.Discard, r.Body)
				<-r.Context().Done()
			}))
			defer server.Close()
			runtime := newTestRuntime(&workStore{}, inference.Config{Endpoint: server.URL, Model: "fixture"}, nil, nil, nil, nil)
			parent := t.Context()
			budget := 30 * time.Millisecond
			if parentFirst {
				var cancel context.CancelFunc
				parent, cancel = context.WithTimeout(parent, 30*time.Millisecond)
				defer cancel()
				budget = time.Second
			}
			started := time.Now()
			var result any
			err := runtime.Observer().BoundedJSON(parent, "fixture", "test", struct{}{}, &result, budget)
			if !errors.Is(err, context.DeadlineExceeded) || time.Since(started) > 2*time.Second {
				t.Fatalf("cancellation err=%v elapsed=%v", err, time.Since(started))
			}
		})
	}
}

func TestProactivityParentCancellationDoesNotCheckpointPartialOutput(t *testing.T) {
	var calls atomic.Int32
	started := make(chan struct{}, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		_, _ = io.Copy(io.Discard, r.Body)
		started <- struct{}{}
		<-r.Context().Done()
	}))
	defer server.Close()
	packet, _, _, work := proactivePipelineFixture()
	store := &proactivePipelineStore{packet: packet}
	runtime := newTestRuntime(store, inference.Config{Endpoint: server.URL, Model: "fixture"}, nil, nil, nil, nil)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	result := make(chan error, 1)
	go func() { result <- runtime.execute(ctx, work) }()
	// Cancel an actual in-flight request, not a wall-clock race with startup.
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		cancel()
		t.Fatal("preparation did not start")
	}
	cancel()
	if err := <-result; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if calls.Load() != 1 || hasPreparedProactiveCheckpoint(t, store) || store.finishCalls != 0 || len(store.events) != 0 {
		t.Fatal("cancelled preparation applied partial work")
	}
}

type localReportModel struct{ t *testing.T }

func (p localReportModel) Complete(ctx context.Context, req llm.Request, _ llm.StreamSink) (llm.Response, error) {
	deadline, ok := ctx.Deadline()
	want := llm.ThinkingEnabled
	if req.System == observer.ProactiveLocalQueryPrompt(ctx) {
		want = llm.ThinkingDisabled
	}
	if !ok || time.Until(deadline) != 180*time.Second || req.Model != "p/auto" || req.Thinking != want {
		p.t.Fatalf("wrong local role or deadline: %v %v %v", req.Model, req.Thinking, time.Until(deadline))
	}
	if req.System == observer.ProactiveLocalUserPrompt(ctx) {
		select {
		case <-ctx.Done():
			return llm.Response{}, ctx.Err()
		case <-time.After(104 * time.Second):
		}
	}
	body := localResearchReply(p.t, req.System, req.Messages[0].Text())
	return llm.Response{Message: llm.Assistant(body)}, nil
}

func TestObserveImagesForwardsOverrideToCapturedRole(t *testing.T) {
	for _, self := range []bool{true, false} {
		builder := Definition{Agent: agent.Agent{ID: workdata.DelegationAppBuilder, Model: agent.Model{Ref: "p/builder", ImageInput: self, Thinking: llm.ThinkingEnabled}}}
		browser := Definition{Agent: agent.Agent{ID: "browser", Model: agent.Model{Ref: "p/vision", ImageInput: true, Thinking: llm.ThinkingEnabled}}}
		ctx := context.WithValue(t.Context(), boundAgent{}, builder)
		ctx = context.WithValue(ctx, definitionsKey{}, Registry{"browser": browser})
		ok := llmtest.Reply{Response: llm.Response{Message: llm.Assistant("ok")}}
		script := &llmtest.Script{Replies: []llmtest.Reply{ok, ok}}
		rt := Runtime{entry: runtimetest.New(script, nil).Run, definitions: func() Registry { t.Fatal("read live definitions"); return nil }}
		run := rt.roleJob(func(ctx context.Context, r *assistantdata.Role) error {
			r.Settled = true
			task := observation.Task{Thinking: llm.ThinkingDisabled, Input: []agent.Item{agent.Text("user", "audit")}}
			if _, err := r.ObserveImages(ctx, task); err != nil {
				return err
			}
			_, err := r.ObserveText(ctx, task)
			return err
		})
		if err := run(ctx, workdata.Work{}); err != nil {
			t.Fatal(err)
		}
		want := browser.Agent.Model.Ref
		if self {
			want = builder.Agent.Model.Ref
		}
		if len(script.Requests) != 2 || script.Requests[1].Model != builder.Agent.Model.Ref || script.Requests[1].Thinking != llm.ThinkingDisabled || script.Requests[0].Model != want || script.Requests[0].Thinking != llm.ThinkingDisabled || builder.Agent.Model.Thinking != llm.ThinkingEnabled || browser.Agent.Model.Thinking != llm.ThinkingEnabled {
			t.Fatalf("self=%t: %+v", self, script.Requests)
		}
	}
}

func TestProactivityLocalReportsUseCapturedModelDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		work, cp, store := localResearchFixture()
		r := fixtureRuntime(store, localReportModel{t}, nil, nil, nil, nil)
		a := r.definition(t.Context(), work)
		a.Model = agent.Model{Ref: "p/auto", Thinking: llm.ThinkingEnabled, Timeout: 180 * time.Second}
		r.SetAgents(func() Registry { return Registry{"proactivity": {Agent: a}} })
		start := time.Now()
		if err := r.Observer().PrepareProactiveLocal(t.Context(), work, &cp, func() error { return nil }); err != nil {
			t.Fatal(err)
		}
		if time.Since(start) != 104*time.Second || cp.LocalStage != "complete" || len(cp.LocalReports.User) != 1 || len(cp.LocalReports.Goals) != 1 {
			t.Fatal("local report did not complete", time.Since(start), cp.LocalStage)
		}
	})
}
