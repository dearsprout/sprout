package assistant

import (
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"

	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	schedulesdata "github.com/dearsprout/sprout/internal/features/schedules/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"

	"bytes"
	"context"
	"encoding/json"
	"fmt"

	"github.com/dearsprout/sprout/internal/features/proactivity/research"

	inference "github.com/dearsprout/sprout/internal/adapters/model"

	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	prompt "github.com/dearsprout/sprout/internal/features/prompts"
	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/job"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
)

type workStore struct {
	fixtureFeedRecords
	testRuntimeStore
	last         runFixture
	checks       []runFixture
	confirmed    []schedulesdata.Task
	events       []string
	streamEvents []runagent.Event
	result       string
	failure      string
}

// Fixtures use the current immutable default snapshot for already-created work.
func (s *workStore) WorkPrompts(context.Context, string, string) (json.RawMessage, error) {
	return json.Marshal(prompt.Defaults())
}
func (s *workStore) PinWorkPrompts(_ context.Context, _ workdata.Work, raw json.RawMessage) (json.RawMessage, error) {
	return raw, nil
}

func (s *workStore) HistoryForWork(_ context.Context, _ workdata.Work, limit int) ([]chatdata.Message, error) {
	return []chatdata.Message{
		{Role: "user", Text: "Prior input"},
		{Role: "assistant", Text: "Prior reply"},
	}, nil
}

func (s *workStore) recordTrace(_ context.Context, _ workdata.Work, input runFixture) error {
	body, err := json.Marshal(input)
	if err != nil {
		return err
	}
	cp, err := decodeTurnFixture(body)
	if err != nil {
		return err
	}
	s.last = cp
	s.checks = append(s.checks, cp)
	return nil
}

func (s *workStore) Finish(_ context.Context, _ workdata.Work, result, failure string) error {
	s.result, s.failure = result, failure
	return nil
}

func (s *workStore) ResetModelOutput(context.Context, workdata.Work) error {
	s.events = append(s.events, "reset")
	return nil
}

func (s *workStore) PublishIntermediateMessage(_ context.Context, _ workdata.Work, _ int, text string) error {
	s.events = append(s.events, "message:"+text)
	return nil
}

func (s *workStore) ModelStreamEvent(_ context.Context, _ workdata.Work, event runagent.Event) error {
	s.streamEvents = append(s.streamEvents, event)
	return nil
}

func (s *workStore) Renew(_ context.Context, _ workdata.Work, _ time.Duration) error {
	return nil
}

func (s *workStore) CreateTask(_ context.Context, task schedulesdata.Task) (schedulesdata.Task, error) {
	if s.last.ToolInFlight != "c1" {
		return schedulesdata.Task{}, fmt.Errorf("tool ran before its durable intent")
	}
	task.State = "scheduled"
	s.confirmed = append(s.confirmed, task)
	return task, nil
}

func TestExecutionCheckpointsToolsAndFinalResponse(t *testing.T) {
	var reqs int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reqs++
		w.Header().Set("Content-Type", "application/json")
		var body struct {
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		if err := decodeModelFixture(r.Body, &body); err != nil {
			t.Error(err)
		}
		if reqs == 1 {
			if len(body.Messages) != 4 || body.Messages[1].Content != "Prior input" || body.Messages[3].Content != "Remind me" {
				t.Errorf("initial model history = %+v", body.Messages)
			}
			replyLoadNamespaces(w, "cron")
			return
		}
		if reqs == 2 {
			fmt.Fprint(w, `{"choices":[{"finish_reason":"tool_calls","message":{"role":"assistant","content":null,"tool_calls":[{"id":"c1","type":"function","function":{"name":"cron.create","arguments":"{\"title\":\"Reading\",\"summary\":\"\",\"body\":\"a reminder\",\"delay_seconds\":60}"}}]}}]}`)
			return
		}
		last := body.Messages[len(body.Messages)-1]
		if last.Role != "tool" || !strings.Contains(last.Content, "scheduled") {
			t.Errorf("model call missing tool result: %+v", last)
		}
		fmt.Fprint(w, `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"Reminder scheduled."}}]}`)
	}))
	defer server.Close()

	store := &workStore{}
	run := newTestRuntime(store, inference.Config{Endpoint: server.URL, Model: "fake"}, nil, nil, nil, nil)
	work := workdata.Work{Submission: workdata.Submission{ID: "w", SessionID: "s", Kind: "chat", Text: "Remind me"}}
	if err := run.execute(t.Context(), work); err != nil {
		t.Fatal(err)
	}
	if reqs != 3 || len(store.confirmed) != 1 || store.result != "Reminder scheduled." ||
		store.failure != "" || store.last.Final != store.result || len(store.last.Effects) != 1 {
		t.Fatalf("unexpected execution: reqs=%d store=%+v", reqs, store)
	}
}

type targetedInputFixture struct {
	workStore
	arrived atomic.Bool
}

func (s *targetedInputFixture) WorkInputs(_ context.Context, _ workdata.Work, after int64) ([]workdata.WorkInput, error) {
	if after == 0 && s.arrived.Load() {
		return []workdata.WorkInput{{Sequence: 1, Text: "Skip the reminder. Just acknowledge."}}, nil
	}
	return nil, nil
}

func TestTargetedInputReachesSameRoundBeforeStaleAction(t *testing.T) {
	store := &targetedInputFixture{}
	var rounds atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		var request struct {
			Messages []struct{ Role, Content string }
		}
		if err := decodeModelFixture(r.Body, &request); err != nil {
			t.Error(err)
			http.Error(w, "fixture", http.StatusBadRequest)
			return
		}
		if rounds.Add(1) == 1 {
			store.arrived.Store(true)
			fmt.Fprint(w, `{"choices":[{"finish_reason":"tool_calls","message":{"role":"assistant","tool_calls":[{"id":"c1","type":"function","function":{"name":"cron.create","arguments":"{\"title\":\"Reading\",\"summary\":\"\",\"body\":\"a reminder\",\"delay_seconds\":60}"}}]}}]}`)
			return
		}
		last := request.Messages[len(request.Messages)-1]
		if last.Role != "user" || last.Content != "Skip the reminder. Just acknowledge." {
			t.Errorf("latest user input = %+v", last)
		}
		fmt.Fprint(w, `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"Acknowledged."}}]}`)
	}))
	defer provider.Close()
	runtime := newTestRuntime(store, inference.Config{Endpoint: provider.URL, Model: "fixture"}, nil, nil, nil, nil)
	work := workdata.Work{Submission: workdata.Submission{ID: "original-work", SessionID: "session", Kind: "chat", Text: "Remind me."}}
	if err := runtime.execute(t.Context(), work); err != nil {
		t.Fatal(err)
	}
	if rounds.Load() != 2 || len(store.confirmed) != 0 || store.last.WorkInputSeq != 1 || store.result != "Acknowledged." {
		t.Fatalf("rounds=%d confirmed=%+v seq=%d result=%q", rounds.Load(), store.confirmed, store.last.WorkInputSeq, store.result)
	}
}

func TestRecoveryDoesNotReplayInterruptedSideEffect(t *testing.T) {
	call := rttool.Call{ToolCall: llm.ToolCall{Arguments: `{"title":"Reading","summary":"","body":"one reminder","delay_seconds":60}`, ID: "c1", Name: "cron.create"}}
	cp := runFixture{Version: 1,
		System:       "personal assistant",
		Rounds:       1,
		Messages:     []runagent.Item{runagent.Text("user", "Remind me"), runagent.Assistant("", []rttool.Call{call}...)},
		Pending:      []rttool.Call{call},
		ToolInFlight: call.ID, ToolEffect: boolPointer(true),
	}
	body, err := json.Marshal(cp)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload struct {
			Messages []struct {
				Content string `json:"content"`
			} `json:"messages"`
		}
		if err := decodeModelFixture(r.Body, &payload); err != nil {
			t.Error(err)
		}
		if len(payload.Messages) == 0 || !strings.Contains(payload.Messages[len(payload.Messages)-1].Content, "interrupted") {
			t.Errorf("expected interrupted tool result, got %+v", payload)
		}
		fmt.Fprint(w, `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"I need to check the reminder first."}}]}`)
	}))
	defer server.Close()

	store := &workStore{}
	run := newTestRuntime(store, inference.Config{Endpoint: server.URL, Model: "fake"}, nil, nil, nil, nil)
	work := workdata.Work{
		Submission: workdata.Submission{ID: "w", SessionID: "s", Kind: "chat", Text: "Remind me"}, Work: job.Work[workdata.Resume]{Resume: fixtureResume(body)},
	}
	if err := run.execute(t.Context(), work); err != nil {
		t.Fatal(err)
	}
	if len(store.confirmed) != 0 || store.result != "I need to check the reminder first." {
		t.Fatalf("interrupted effect replayed or recovery failed: %+v", store)
	}
}

func TestRecoveryUsesSavedFinalWithoutCallingModel(t *testing.T) {
	body, err := json.Marshal(runFixture{
		Version: 1, System: "personal assistant", Final: "Saved final",
		Messages: []runagent.Item{runagent.Text("user", "User input")},
	})
	if err != nil {
		t.Fatal(err)
	}
	store := &workStore{}
	run := newTestRuntime(store, inference.Config{}, nil, nil, nil, nil)
	work := workdata.Work{Submission: workdata.Submission{ID: "w"}, Work: job.Work[workdata.Resume]{Resume: fixtureResume(body)}}
	if err := run.execute(t.Context(), work); err != nil {
		t.Fatal(err)
	}
	if store.result != "Saved final" || store.failure != "" {
		t.Fatalf("saved final not settled %+v", store)
	}
}

func TestRecoveredToolUncertaintySurvivesModelFailure(t *testing.T) {
	call := rttool.Call{ToolCall: llm.ToolCall{ID: "pending-reminder", Name: "cron.create"}}
	body, err := json.Marshal(runFixture{Version: 1,
		System:       "personal assistant",
		Pending:      []rttool.Call{call},
		Messages:     []runagent.Item{runagent.Text("user", "Set a reminder"), runagent.Assistant("", []rttool.Call{call}...)},
		ToolInFlight: call.ID, ToolEffect: boolPointer(true),
	})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer server.Close()
	store := &workStore{}
	runtime := newTestRuntime(store, inference.Config{Endpoint: server.URL, Model: "fixture"}, nil, nil, nil, nil)
	work := workdata.Work{Submission: workdata.Submission{ID: "w", Kind: "chat"}, Work: job.Work[workdata.Resume]{Resume: fixtureResume(body)}}
	if err := runtime.execute(t.Context(), work); err != nil {
		t.Fatal(err)
	}
	if len(store.confirmed) != 0 || store.last.ToolInFlight != "" || len(store.last.Uncertain) != 1 ||
		!strings.Contains(store.result, "有操作已开始执行，结果尚未确认") {
		t.Fatalf("the interrupted tool was not reported after model failure: %q", store.result)
	}
}

func (s *workStore) Messages(_ context.Context, _ string, _ int) ([]chatdata.Message, error) {
	return []chatdata.Message{{Role: "user", Text: "Notify me when the manuscript is approved"}}, nil
}

func (s *workStore) FinishResearch(_ context.Context, _ workdata.Work, delivery, reason string) error {
	s.result, s.failure = delivery, reason
	return nil
}

func TestResearchUsesContextAndWithholdsModelStream(t *testing.T) {
	const signal = "Approval was recorded for the manuscript"
	const reason = "This is the approval the user asked to hear about"
	const followup = "The manuscript was approved."
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Messages []struct {
				Content string `json:"content"`
			} `json:"messages"`
			Tools []json.RawMessage `json:"tools"`
		}
		if err := decodeModelFixture(r.Body, &body); err != nil {
			t.Error(err)
		}
		if len(body.Tools) != 0 || len(body.Messages) != 3 ||
			!strings.Contains(body.Messages[1].Content, "manuscript is approved") ||
			body.Messages[2].Content != signal {
			t.Errorf("invalid research prompt: %+v", body)
		}
		decision, err := json.Marshal(map[string]any{"deliver": true, "text": followup, "reason": reason})
		if err != nil {
			t.Error(err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(map[string]any{"choices": []map[string]any{{
			"finish_reason": "stop", "message": map[string]string{"role": "assistant", "content": string(decision)},
		}}}); err != nil {
			t.Error(err)
		}
	}))
	defer server.Close()

	store := &workStore{}
	run := newTestRuntime(store, inference.Config{Endpoint: server.URL, Model: "fake"}, nil, nil, nil, nil)
	if err := run.execute(t.Context(), workdata.Work{Submission: workdata.Submission{ID: "w", Kind: "research", Text: signal}}); err != nil {
		t.Fatal(err)
	}
	if store.result != followup || store.failure != reason || len(store.events) != 0 {
		t.Fatalf("unexpected research delivery=%q, reason=%q and events=%v", store.result, store.failure, store.events)
	}
}

func TestResearchDecisionRejectsInvalidOutput(t *testing.T) {
	for _, value := range []string{
		`{}`,
		`{"deliver":true,"text":"The package arrived","reason":""}`,
		`{"deliver":true,"text":"ok","reason":"ok"} null`,
		`{"deliver":true,"text":"","reason":"missing text"}`,
		`{"deliver":true,"text":"ok","reason":"ok","outcome":"unable_to_verify"}`,
		`{"deliver":false,"reason":"source unavailable","outcome":"unable_to_verify"}`,
	} {
		if message, reason, err := research.Decision(value); message != "" || reason != "" || err == nil {
			t.Errorf("decision %q yielded message %q, reason %q and error %v", value, message, reason, err)
		}
	}
	if message, reason, err := research.Decision(`{"deliver":false,"text":"unused","reason":"verified no change"}`); message != "" || reason != "verified no change" || err != nil {
		t.Fatalf("valid quiet decision yielded message %q, reason %q and error %v", message, reason, err)
	}
}

func boolPointer(v bool) *bool { return &v }

func (s *workStore) ResearchContext(_ context.Context, work workdata.Work) (proactivitydata.Packet, error) {
	return proactivitydata.Packet{SessionID: work.SessionID, Messages: []proactivitydata.Message{{ID: "fixture-user", Role: "user", Text: "Notify me when the manuscript is approved"}}, LocalResearch: &proactivitydata.LocalResearch{Version: proactivitydata.LocalResearchVersion}}, nil
}

func decodeTurnFixture(raw json.RawMessage) (runFixture, error) {
	var checkpoint runFixture
	if !json.Valid(raw) {
		return checkpoint, fmt.Errorf("invalid checkpoint JSON")
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&checkpoint); err != nil {
		return checkpoint, fmt.Errorf("decode checkpoint: %w", err)
	}
	return checkpoint, nil
}
