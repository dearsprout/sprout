package assistant

import (
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"

	"context"
	"errors"
	"fmt"

	inference "github.com/dearsprout/sprout/internal/adapters/model"

	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
	harness "github.com/dearsprout/sprout/internal/runtime/agent/retry"
)

const invalidCallReply = `{"choices":[{"finish_reason":"tool_calls","message":{"tool_calls":[{"function":{"name":"cron.create","arguments":"{}"}}]}}]}`
const validFinalReply = `{"choices":[{"finish_reason":"stop","message":{"content":"Done"}}]}`

func TestModelRecoveryPreservesPriorToolResult(t *testing.T) {
	var requests [][]byte
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		requests = append(requests, b)
		switch len(requests) {
		case 1:
			replyLoadNamespaces(w, "cron")
		case 2:
			fmt.Fprint(w, `{"choices":[{"finish_reason":"tool_calls","message":{"tool_calls":[{"id":"c1","function":{"name":"cron.create","arguments":"{\"title\":\"Reading\",\"summary\":\"\",\"body\":\"a reminder\",\"delay_seconds\":60}"}}]}}]}`)
		case 3:
			fmt.Fprint(w, invalidCallReply)
		default:
			fmt.Fprint(w, validFinalReply)
		}
	}))
	defer server.Close()
	store := &workStore{}
	run := newTestRuntime(store, inference.Config{Endpoint: server.URL, Model: "fake"}, nil, nil, nil, nil)
	work := workdata.Work{Submission: workdata.Submission{ID: "w", SessionID: "s", Kind: "chat", Text: "Remind me"}}
	if err := run.execute(t.Context(), work); err != nil {
		t.Fatal(err)
	}
	if len(requests) != 4 || string(requests[2]) != string(requests[3]) || len(store.confirmed) != 1 || store.result != "Done" || store.failure != "" || len(store.last.Recovery.Used) != 0 {
		t.Fatalf("requests=%d effects=%d result=%q failed=%q", len(requests), len(store.confirmed), store.result, store.failure)
	}
	reserved := false
	for _, cp := range store.checks {
		if cp.Recovery.Used[harness.RetryProtocol] == 1 {
			reserved = true
			if cp.Rounds != 2 || len(cp.Effects) != 1 {
				t.Fatalf("lost tool state: %+v", cp)
			}
		}
	}
	if !reserved {
		t.Fatal("retry not checkpointed")
	}
	var active string
	starts := map[string]bool{}
	for _, e := range store.streamEvents {
		switch e.Kind {
		case runagent.InferenceStarted:
			if active != "" || e.AttemptID == "" || starts[e.AttemptID] {
				t.Fatal("overlapping attempts")
			}
			active = e.AttemptID
			starts[active] = true
		case runagent.InferenceComplete:
			if e.AttemptID != active {
				t.Fatal("wrong cleanup")
			}
			active = ""
		}
	}
	if active != "" || len(starts) != 4 {
		t.Fatalf("attempts=%v active=%s", starts, active)
	}
}

func TestModelRecoveryBoundsAndVisibility(t *testing.T) {
	for _, tc := range []struct {
		name    string
		visible bool
		budget  int
		want    int
	}{
		{"retry exhausted", false, 0, 2}, {"unreviewed partial", true, 0, 2}, {"restored reserved retry", false, 1, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				if tc.visible {
					w.Header().Set("Content-Type", "text/event-stream")
					fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"Already visible"}}]}`+"\n\n")
					fmt.Fprint(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"name":"cron.create","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`+"\n\n")
					return
				}
				fmt.Fprint(w, invalidCallReply)
			}))
			defer server.Close()
			store := &workStore{}
			run := newTestRuntime(store, inference.Config{Endpoint: server.URL, Model: "fake"}, nil, nil, nil, nil)
			cp := runFixture{Version: 1, System: "fixture", Messages: []runagent.Item{runagent.Text("user", "hello")}, Recovery: harness.RetryState{Used: map[harness.RetryClass]int{harness.RetryProtocol: tc.budget}}}
			work := workdata.Work{Submission: workdata.Submission{ID: "w", SessionID: "s", Kind: "chat"}}
			done, err := run.modelRound(t.Context(), work, &cp)
			if err != nil || !done || calls != tc.want || !strings.Contains(store.failure, "missing_call_id") || len(cp.Pending) != 0 || len(store.confirmed) != 0 {
				t.Fatalf("done=%v calls=%d err=%v failure=%s", done, calls, err, store.failure)
			}
		})
	}
}

type failedInferenceStore struct {
	workStore
	where   string
	failErr error
}

func (s *failedInferenceStore) recordTrace(ctx context.Context, w workdata.Work, cp runFixture) error {
	if s.where == "retry" && cp.Recovery.Used[harness.RetryProtocol] > 0 {
		return s.failErr
	}
	return s.workStore.recordTrace(ctx, w, cp)
}
func (s *failedInferenceStore) ModelStreamEvent(ctx context.Context, w workdata.Work, e runagent.Event) error {
	if s.where == "cleanup" && e.Kind == runagent.InferenceComplete {
		return s.failErr
	}
	return s.workStore.ModelStreamEvent(ctx, w, e)
}
func TestModelRecoveryStopsOnPersistenceFailure(t *testing.T) {
	for _, where := range []string{"retry", "cleanup"} {
		t.Run(where, func(t *testing.T) {
			calls := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls++; fmt.Fprint(w, invalidCallReply) }))
			defer server.Close()
			want := errors.New("store unavailable")
			store := &failedInferenceStore{where: where, failErr: want}
			run := newTestRuntime(store, inference.Config{Endpoint: server.URL, Model: "fake"}, nil, nil, nil, nil)
			cp := runFixture{Version: 1, System: "fixture", Messages: []runagent.Item{runagent.Text("user", "hello")}}
			done, err := run.modelRound(t.Context(), workdata.Work{Submission: workdata.Submission{ID: "w", SessionID: "s", Kind: "chat"}}, &cp)
			if done || !errors.Is(err, want) || calls != 1 || store.failure != "" {
				t.Fatalf("done=%v err=%v calls=%d terminal=%s", done, err, calls, store.failure)
			}
		})
	}
}

func TestNewInputStartsFreshModelRetryBudget(t *testing.T) {
	store := &packageIndependentInputStore{}
	run := newTestRuntime(store, inference.Config{}, nil, nil, nil, nil)
	cp := runFixture{Version: 1, System: "saved", Messages: []runagent.Item{runagent.Text("user", "initial")}, Active: true, Recovery: harness.RetryState{Used: map[harness.RetryClass]int{harness.RetryProtocol: 1}}}
	if err := run.applyWorkInputs(t.Context(), workdata.Work{Submission: workdata.Submission{ID: "w", SessionID: "s", Kind: "chat"}}, &cp); err != nil {
		t.Fatal(err)
	}
	if len(cp.Recovery.Used) != 0 || cp.WorkInputSeq != 1 || cp.Active {
		t.Fatalf("new request kept failed inference budget: %+v", cp)
	}
}

func TestRecoveryClassesKeepNormalRoundAndRestoreNotice(t *testing.T) {
	for _, tc := range []struct {
		name, first, notice string
		class               harness.RetryClass
	}{
		{"provider", "", "", harness.RetryProvider},
		{"truncated tool", `{"choices":[{"finish_reason":"length","message":{"content":"PRIVATE-TRUNCATED","tool_calls":[{"id":"c","function":{"name":"file.write","arguments":"{"}}]}}]}`, "前一次生成因超出长度限制被拒收", harness.RetryOutputLimit},
		{"thinking only", `{"choices":[{"finish_reason":"stop","message":{"reasoning_content":"PRIVATE-THOUGHT"}}]}`, "上一轮仅有内部思考", harness.RetryThinkingOnly},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				data, _ := io.ReadAll(r.Body)
				if calls == 1 {
					if tc.first == "" {
						w.WriteHeader(503)
					} else {
						fmt.Fprint(w, tc.first)
					}
					return
				}
				if tc.notice != "" && !strings.Contains(string(data), tc.notice) {
					t.Error("missing recovery notice")
				}
				if strings.Contains(string(data), "PRIVATE-") {
					t.Error("failed output entered history")
				}
				fmt.Fprint(w, validFinalReply)
			}))
			defer server.Close()
			store := &workStore{}
			run := newTestRuntime(store, inference.Config{Endpoint: server.URL, Model: "fake"}, nil, nil, nil, nil)
			work := workdata.Work{Submission: workdata.Submission{ID: "w", SessionID: "s", Kind: "chat", Text: "hello"}}
			if err := run.execute(t.Context(), work); err != nil {
				t.Fatal(err)
			}
			if calls != 2 || store.last.Rounds != 1 || store.failure != "" {
				t.Fatalf("calls=%d round=%d failure=%s", calls, store.last.Rounds, store.failure)
			}
			reserved := false
			for _, cp := range store.checks {
				if cp.Recovery.Used[tc.class] == 1 {
					reserved = true
					if cp.Rounds != 0 {
						t.Fatal("retry spent exploration round")
					}
				}
			}
			if !reserved {
				t.Fatal("retry not persisted")
			}
		})
	}
}

func TestModelRecoveryResumeDoesNotRepeatPublicOutputOrExhaustedRequest(t *testing.T) {
	for _, visible := range []bool{false, true} {
		t.Run(fmt.Sprint(visible), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("unexpected model retry") }))
			defer server.Close()
			store := &workStore{}
			run := newTestRuntime(store, inference.Config{Endpoint: server.URL, Model: "fake"}, nil, nil, nil, nil)
			cp := runFixture{Version: 1, System: "fixture", Messages: []runagent.Item{runagent.Text("user", "hello")}, Active: true, Visible: visible}
			if !visible {
				cp.Recovery = harness.RetryState{Used: map[harness.RetryClass]int{harness.RetryProvider: 2}, Last: harness.RetryProvider, Exhausted: harness.RetryProvider}
			}
			done, err := run.modelRound(t.Context(), workdata.Work{Submission: workdata.Submission{ID: "w", SessionID: "s", Kind: "chat"}}, &cp)
			if err != nil || !done || store.failure == "" {
				t.Fatal(done, err, store.failure)
			}
		})
	}
}

func TestModelRecoveryRestoresLengthNotice(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		if !strings.Contains(string(data), "前一次生成因超出长度限制被拒收") {
			t.Error("lost notice on resume")
		}
		fmt.Fprint(w, validFinalReply)
	}))
	defer server.Close()
	store := &workStore{}
	run := newTestRuntime(store, inference.Config{Endpoint: server.URL, Model: "fake"}, nil, nil, nil, nil)
	cp := runFixture{Version: 1, System: "fixture", Messages: []runagent.Item{runagent.Text("user", "hello")}, Recovery: harness.RetryState{Used: map[harness.RetryClass]int{harness.RetryOutputLimit: 1}, Last: harness.RetryOutputLimit}}
	if _, err := run.modelRound(t.Context(), workdata.Work{Submission: workdata.Submission{ID: "w", SessionID: "s", Kind: "chat"}}, &cp); err != nil {
		t.Fatal(err)
	}
}
