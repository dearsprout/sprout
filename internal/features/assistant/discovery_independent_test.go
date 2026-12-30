package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	inference "github.com/dearsprout/sprout/internal/adapters/model"
	"github.com/dearsprout/sprout/internal/capabilities/browser"
	delegationdata "github.com/dearsprout/sprout/internal/features/delegation/contract"
	"github.com/dearsprout/sprout/internal/features/tool/discovery"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/job"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
	permissions "github.com/dearsprout/sprout/internal/security/review/permission"
	"github.com/dearsprout/sprout/internal/shared/toolresult"
)

type packageIndependentInputStore struct{ workStore }

func (s *packageIndependentInputStore) WorkInputs(context.Context, workdata.Work, int64) ([]workdata.WorkInput, error) {
	return []workdata.WorkInput{{Sequence: 1, Text: "also summarize the result"}}, nil
}

type packageIndependentCoordinatorStore struct{ workStore }

func (s *packageIndependentCoordinatorStore) ParkDelegation(context.Context, workdata.Work, runagent.Checkpoint, delegationdata.WaitPolicy) (bool, error) {
	return true, nil
}
func (s *packageIndependentCoordinatorStore) DelegatedChildren(context.Context, workdata.Work) ([]workdata.Work, error) {
	return []workdata.Work{{Work: job.Work[workdata.Resume]{State: "completed", Result: "done"}}}, nil
}

func TestDiscoveryInputPreservesDiscoveryCheckpoint(t *testing.T) {
	store := &packageIndependentInputStore{}
	r := newTestRuntime(store, inference.Config{}, nil, nil, nil, nil)
	cp := runFixture{Version: 1,
		System:         "saved",
		Rounds:         9,
		Messages:       []runagent.Item{runagent.Text("user", "task")},
		DiscoverySteps: 8, LoadedNamespaces: []string{"cron"},
	}
	work := workdata.Work{Submission: workdata.Submission{ID: "qa", SessionID: "qa-session", Kind: "chat"}}
	if err := r.applyWorkInputs(t.Context(), work, &cp); err != nil {
		t.Fatal(err)
	}
	if cp.Rounds < 9 {
		t.Fatalf("round identity moved backwards: %d", cp.Rounds)
	}
}
func TestDiscoveryCoordinatorPreservesDiscoveryCheckpoint(t *testing.T) {
	store := &packageIndependentCoordinatorStore{}
	r := newTestRuntime(store, inference.Config{}, nil, nil, nil, nil)
	cp := runFixture{Version: 1,
		System:         "saved",
		Rounds:         9,
		Messages:       []runagent.Item{runagent.Text("user", "task")},
		DiscoverySteps: 8,
		Join:           true,
	}
	work := workdata.Work{Submission: workdata.Submission{ID: "qa", SessionID: "qa-session", Kind: "subagent", DelegationDepth: 1, DelegationRecipientID: "qa-parent"}}
	if !work.CanCoordinate() {
		t.Fatal("invalid coordinator fixture")
	}
	if err := r.prepareCoordinatorSynthesis(t.Context(), work, &cp); err != nil {
		t.Fatal(err)
	}
	if cp.Rounds < 9 {
		t.Fatalf("round identity moved backwards: %d", cp.Rounds)
	}
}

func packageIndependentReply(w http.ResponseWriter, calls []rttool.Call) {
	message := map[string]any{"role": "assistant", "content": "finished"}
	reason := "stop"
	if len(calls) > 0 {
		reason = "tool_calls"
		message["content"] = nil
		wire := []any{}
		for _, call := range calls {
			wire = append(wire, map[string]any{"id": call.ID, "type": "function", "function": map[string]any{"name": call.Name, "arguments": call.Arguments}})
		}
		message["tool_calls"] = wire
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"finish_reason": reason, "message": message}}})
}
func TestDiscoveryBudget(t *testing.T) {
	for _, tc := range []struct {
		name            string
		loads, business int
		mixed, success  bool
		expected        int
	}{
		{name: "identical rejections get two repair steps only", business: 99, expected: 12},
		{name: "eight extra loads and eighth business final", loads: 8, business: 7, success: true, expected: 16},
		{name: "duplicate loads bounded", loads: 99, expected: 18},
		{name: "mixed rounds consume business", loads: 99, mixed: true, expected: 10},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var requests atomic.Int32
			model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				n := int(requests.Add(1))
				calls := []rttool.Call{}
				if n <= tc.loads {
					calls = append(calls, rttool.Call{ToolCall: llm.ToolCall{Arguments: `{"paths":["cron"]}`, ID: fmt.Sprintf("load-%d", n), Name: discovery.LoadToolNamespace}})
				}
				if tc.mixed || n > tc.loads && n <= tc.loads+tc.business {
					calls = append(calls, rttool.Call{ToolCall: llm.ToolCall{Arguments: `{}`, ID: fmt.Sprintf("bad-%d", n), Name: "nonexistent_independent_business"}})
				}
				packageIndependentReply(w, calls)
			}))
			defer model.Close()
			store := &workStore{}
			r := newTestRuntime(store, inference.Config{Endpoint: model.URL, Model: "qa"}, nil, nil, nil, nil)
			work := workdata.Work{Submission: workdata.Submission{ID: "budget", SessionID: "qa", Kind: "chat", Text: "fixture"}}
			if err := r.execute(t.Context(), work); err != nil {
				t.Fatal(err)
			}
			if int(requests.Load()) != tc.expected {
				t.Fatalf("requests=%d want=%d", requests.Load(), tc.expected)
			}
			if tc.success {
				if store.failure != "" || store.result != "finished" {
					t.Fatalf("result=%q failure=%q", store.result, store.failure)
				}
			} else if store.failure != "summary_attempted_tools" {
				t.Fatalf("failure=%q", store.failure)
			}
			for _, cp := range store.checks {
				for _, msg := range cp.Messages {
					for _, call := range msg.Calls() {
						if call.Step < 1 || call.Step > tc.expected {
							t.Fatalf("bad durable round: %+v", call)
						}
					}
				}
			}
		})
	}
}
func TestDiscoveryRejectsSproutEagerCheckpoint(t *testing.T) {
	var seen atomic.Bool
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) { seen.Store(true); packageIndependentReply(w, nil) }))
	defer model.Close()
	store := &workStore{}
	r := newTestRuntime(store, inference.Config{Endpoint: model.URL, Model: "qa"}, nil, nil, nil, nil)
	cp := runFixture{Version: 1, System: "old saved prompt", Messages: []runagent.Item{runagent.Text("user", "old")}}
	raw, _ := json.Marshal(cp)
	if err := r.execute(t.Context(), workdata.Work{Submission: workdata.Submission{ID: "old", SessionID: "old-session", Kind: "chat"}, Work: job.Work[workdata.Resume]{Resume: &workdata.Resume{Records: map[string]json.RawMessage{"conversation": raw}}}}); err != nil {
		t.Fatal(err)
	}
	if seen.Load() || store.failure == "" || store.result != "" {
		t.Fatal("old eager checkpoint reached provider")
	}
}
func TestDiscoveryDeferredInterruptedEffect(t *testing.T) {
	store := &workStore{}
	call := rttool.Call{ToolCall: llm.ToolCall{Arguments: `{"title":"Reading","summary":"","body":"once","delay_seconds":60}`, ID: "c1", Name: "cron.create"}, Step: 2}
	cp := runFixture{Version: 1,
		System:           "saved",
		Rounds:           2,
		Pending:          []rttool.Call{call},
		Messages:         []runagent.Item{runagent.Text("user", "reminder"), runagent.Assistant("", []rttool.Call{call}...)},
		LoadedNamespaces: []string{"cron"}, DiscoverySteps: 1,
	}
	cp.BeginTool(call.ID, true)
	raw, _ := json.Marshal(cp)
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) { packageIndependentReply(w, nil) }))
	defer model.Close()
	r := newTestRuntime(store, inference.Config{Endpoint: model.URL, Model: "qa"}, nil, nil, nil, nil)
	if err := r.execute(t.Context(), workdata.Work{Submission: workdata.Submission{ID: "effect", SessionID: "qa", Kind: "chat"}, Work: job.Work[workdata.Resume]{Resume: fixtureResume(raw)}}); err != nil {
		t.Fatal(err)
	}
	if len(store.confirmed) != 0 || !slices.Contains(store.last.Uncertain, "cron.create") {
		t.Fatalf("interrupted action replayed or lost: %+v", store.last)
	}
	if msg := store.last.Messages[len(store.last.Messages)-2]; msg.ToolOutcome != toolresult.ToolUnknown || msg.ToolRound != 2 {
		t.Fatalf("receipt identity changed: %+v", msg)
	}
}

type packageIndependentDiskStore struct {
	workStore
	path       string
	failLoaded bool
	failed     bool
}

func (s *packageIndependentDiskStore) recordTrace(ctx context.Context, work workdata.Work, cp runFixture) error {
	raw, err := json.Marshal(cp)
	if err != nil {
		return err
	}
	if s.failLoaded && !s.failed && len(cp.LoadedNamespaces) > 0 {
		s.failed = true
		return errors.New("independent simulated checkpoint write failure")
	}
	if err := os.WriteFile(s.path, raw, 0600); err != nil {
		return err
	}
	return s.workStore.recordTrace(ctx, work, cp)
}
func TestDiscoveryDiscoveryCrashResumeAndBusinessCall(t *testing.T) {
	for _, crash := range []bool{false, true} {
		t.Run(fmt.Sprintf("crash=%v", crash), func(t *testing.T) {
			var requests atomic.Int32
			model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				var body struct {
					Tools    []struct{ Function llm.Tool }
					Messages []struct{ Role, Content string }
				}
				if err := decodeModelFixture(req.Body, &body); err != nil {
					t.Error(err)
				}
				names := []string{}
				for _, item := range body.Tools {
					names = append(names, item.Function.Name)
				}
				switch n := requests.Add(1); n {
				case 1:
					slices.Sort(names)
					if !slices.Equal(names, []string{"memory.get", "memory.search", "skill.open", "skill.read", discovery.LoadToolNamespace}) {
						t.Errorf("initial request leaked: %v", names)
					}
					if !strings.Contains(body.Messages[0].Content, `"cron"`) || !strings.Contains(body.Messages[0].Content, `"paths"`) {
						t.Error("namespace discovery missing")
					}
					packageIndependentReply(w, []rttool.Call{{ToolCall: llm.ToolCall{Arguments: `{"paths":["cron","artifact","cron"]}`, ID: "load", Name: discovery.LoadToolNamespace}}})
				case 2:
					if !slices.Contains(names, "cron.create") || !slices.Contains(names, "artifact.write") || slices.Contains(names, "settings_update") {
						t.Errorf("loaded schema projection: %v", names)
					}
					if !strings.Contains(body.Messages[len(body.Messages)-1].Content, "Loaded 2 namespace(s)") {
						t.Error("schema receipt not preserved")
					}
					packageIndependentReply(w, []rttool.Call{{ToolCall: llm.ToolCall{Arguments: `{"title":"Reading","summary":"","body":"one reminder","delay_seconds":60}`, ID: "c1", Name: "cron.create"}}})
				default:
					packageIndependentReply(w, nil)
				}
			}))
			defer model.Close()
			store := &packageIndependentDiskStore{path: filepath.Join(t.TempDir(), "checkpoint.json"), failLoaded: crash}
			config := inference.Config{Endpoint: model.URL, Model: "independent"}
			r := newTestRuntime(store, config, nil, nil, nil, nil)
			work := workdata.Work{Submission: workdata.Submission{ID: "lifecycle", SessionID: "qa-session", Kind: "chat", Text: "remind me"}}
			err := r.execute(t.Context(), work)
			if crash {
				if err == nil || !strings.Contains(err.Error(), "simulated") {
					t.Fatalf("missing checkpoint failure: %v", err)
				}
				raw, readErr := os.ReadFile(store.path)
				if readErr != nil {
					t.Fatal(readErr)
				}
				durable, decodeErr := decodeTurnFixture(raw)
				if decodeErr != nil {
					t.Fatal(decodeErr)
				}
				if len(durable.LoadedNamespaces) != 0 || durable.ToolInFlight != "load" || len(durable.Pending) != 1 {
					t.Fatalf("failed commit polluted durable checkpoint: %+v", durable)
				}
				work.Resume = fixtureResume(raw)
				r = newTestRuntime(store, config, nil, nil, nil, nil)
				err = r.execute(t.Context(), work)
			}
			if err != nil {
				t.Fatal(err)
			}
			if requests.Load() != 3 || len(store.confirmed) != 1 || store.failure != "" || store.result != "finished" {
				t.Fatalf("requests=%d confirmed=%d failure=%q result=%q", requests.Load(), len(store.confirmed), store.failure, store.result)
			}
			if !slices.Equal(store.last.LoadedNamespaces, []string{"cron", "artifact"}) || store.last.DiscoverySteps != 1 || store.last.Rounds != 3 {
				t.Fatalf("bad restored state: %+v", store.last)
			}
			for _, cp := range store.checks {
				if len(cp.LoadedNamespaces) > 0 && len(cp.Pending) > 0 && cp.Pending[0].ID == "load" {
					t.Fatal("loaded state persisted before receipt/pending dequeue")
				}
			}
			other := work
			other.Resume = nil
			other.SessionID = "another-session"
			other.ID = "another-work"
			fresh, freshErr := r.prepare(t.Context(), other)
			if freshErr != nil || len(fresh.LoadedNamespaces) != 0 {
				t.Fatalf("cross-session/work leak: %+v %v", fresh, freshErr)
			}
		})
	}
}
func TestDiscoveryLoadFailureDuplicateAndResume(t *testing.T) {
	store := &workStore{}
	r := newTestRuntime(store, inference.Config{}, nil, nil, nil, nil)
	work := workdata.Work{Submission: workdata.Submission{ID: "load-errors", SessionID: "qa-session", Kind: "chat", Text: "fixture"}}
	cp, err := r.prepare(t.Context(), work)
	if err != nil {
		t.Fatal(err)
	}
	inputs := []struct {
		args    string
		outcome toolresult.Outcome
		want    []string
	}{
		{`{"paths":["cron","does_not_exist"]}`, toolresult.ToolFailed, nil},
		{`{"paths":[]}`, toolresult.ToolFailed, nil},
		{`{"namespace":"cron"}`, toolresult.ToolNotDispatched, nil},
		{`{"paths":["cron","cron"]}`, toolresult.ToolCompleted, []string{"cron"}},
		{`{"paths":["cron"]}`, toolresult.ToolCompleted, []string{"cron"}},
	}
	for i, input := range inputs {
		call := rttool.Call{ToolCall: llm.ToolCall{Arguments: input.args, ID: fmt.Sprintf("load-%d", i), Name: discovery.LoadToolNamespace}, Step: i + 1}
		cp.Rounds = i + 1
		cp.DiscoverySteps = i + 1
		cp.Pending = []rttool.Call{call}
		cp.Messages = append(cp.Messages, runagent.Assistant("", []rttool.Call{call}...))
		if err := r.executeTool(t.Context(), work, &cp); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(store.last.LoadedNamespaces, input.want) {
			t.Fatalf("input %s loaded=%v", input.args, store.last.LoadedNamespaces)
		}
		msg := store.last.Messages[len(store.last.Messages)-1]
		if msg.ToolOutcome != input.outcome || msg.ToolRound != i+1 {
			t.Fatalf("input %s receipt=%+v", input.args, msg)
		}
		raw, _ := json.Marshal(store.last)
		cp, err = decodeTurnFixture(raw)
		if err != nil {
			t.Fatal(err)
		}
	}
}
func TestDiscoveryExhaustedContinuationBudget(t *testing.T) {
	for _, coordinator := range []bool{false, true} {
		t.Run(fmt.Sprintf("coordinator=%v", coordinator), func(t *testing.T) {
			cp := runFixture{Version: 1,
				System:         "saved",
				Rounds:         16,
				Messages:       []runagent.Item{runagent.Text("user", "task")},
				DiscoverySteps: 8,
			}
			work := workdata.Work{Submission: workdata.Submission{ID: "qa", SessionID: "qa-session", Kind: "chat"}}
			if coordinator {
				store := &packageIndependentCoordinatorStore{}
				r := newTestRuntime(store, inference.Config{}, nil, nil, nil, nil)
				work.Kind = "subagent"
				work.DelegationDepth = 1
				work.DelegationRecipientID = "parent"
				cp.Join = true
				if err := r.prepareCoordinatorSynthesis(t.Context(), work, &cp); err != nil {
					t.Fatal(err)
				}
			} else {
				store := &packageIndependentInputStore{}
				r := newTestRuntime(store, inference.Config{}, nil, nil, nil, nil)
				if err := r.applyWorkInputs(t.Context(), work, &cp); err != nil {
					t.Fatal(err)
				}
			}
			if cp.Rounds != 16 || cp.DiscoverySteps != 8 || cp.Extension != 1 || remainingModelRounds(cp) != 1 {
				t.Fatalf("bad allowance: %+v", cp)
			}
			var requests atomic.Int32
			model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				requests.Add(1)
				var body struct{ Tools []any }
				if err := decodeModelFixture(req.Body, &body); err != nil {
					t.Error(err)
				}
				if coordinator && len(body.Tools) != 0 {
					t.Error("coordinator synthesis acquired tools")
				}
				packageIndependentReply(w, nil)
			}))
			defer model.Close()
			store := &workStore{}
			r := newTestRuntime(store, inference.Config{Endpoint: model.URL, Model: "qa"}, nil, nil, nil, nil)
			work.Resume, _ = fixtureValue(cp)
			if err := r.execute(t.Context(), work); err != nil {
				t.Fatal(err)
			}
			if requests.Load() != 1 || store.result != "finished" || store.last.Rounds != 17 || remainingModelRounds(store.last) != 0 {
				t.Fatalf("extra round settlement: requests=%d result=%q cp=%+v", requests.Load(), store.result, store.last)
			}
		})
	}
}

type packageIndependentDeniedStore struct {
	workStore
	actions []permissions.Action
}

func (s *packageIndependentDeniedStore) PrepareDispatch(_ context.Context, _ workdata.Work, action permissions.Action, _ runagent.Checkpoint) (permissions.Authorization, error) {
	s.actions = append(s.actions, action)
	return permissions.Authorization{Result: permissions.Deny, Reason: "policy_denied"}, nil
}
func TestDiscoveryLoadedNamespaceCannotBypassApproval(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	fixture := &browserOutcomeFixture{}
	manager := browser.New(ctx, fixture, fixture)
	defer func() { cancel(); manager.Wait() }()
	if _, err := manager.OpenApproved(ctx, "qa-session", "qa", "window", "", outcomeBrowserAddress, outcomeBrowserAddress); err != nil {
		t.Fatal(err)
	}
	store := &packageIndependentDeniedStore{}
	r := newTestRuntime(store, inference.Config{}, nil, nil, manager, nil)
	call := rttool.Call{ToolCall: llm.ToolCall{Arguments: `{"tab":"t1","intent":"Test operation","actions":[{"ref":"button","kind":"click"}]}`, ID: "click", Name: "browser.act"}, Step: 2}
	cp := runFixture{Version: 1,
		System:           "saved",
		Rounds:           2,
		Pending:          []rttool.Call{call},
		Messages:         []runagent.Item{runagent.Text("user", "click"), runagent.Assistant("", []rttool.Call{call}...)},
		LoadedNamespaces: []string{"browser"}, DiscoverySteps: 1,
	}
	work := workdata.Work{Submission: workdata.Submission{ID: "qa", SessionID: "qa-session", Kind: "subagent", DelegationRole: workdata.DelegationBrowser}}
	if err := r.executeTool(ctx, work, &cp); err != nil {
		t.Fatal(err)
	}
	if len(fixture.clicked) != 0 || len(store.actions) != 1 || store.actions[0].Key != "2:click" {
		t.Fatalf("approval bypass or action identity change: clicked=%v actions=%+v", fixture.clicked, store.actions)
	}
	if msg := store.last.Messages[len(store.last.Messages)-1]; msg.ToolOutcome != toolresult.ToolNotDispatched || msg.ToolRound != 2 {
		t.Fatalf("bad blocked receipt: %+v", msg)
	}
	if len(store.last.Effects) != 0 || len(store.last.Pending) != 0 || store.last.ToolInFlight != "" {
		t.Fatalf("blocked action recorded as effect: %+v", store.last)
	}
}
