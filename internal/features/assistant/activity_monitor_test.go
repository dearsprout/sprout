package assistant

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	inference "github.com/dearsprout/sprout/internal/adapters/model"
	"github.com/dearsprout/sprout/internal/bootstrap/testdata/runtimetest"
	"github.com/dearsprout/sprout/internal/features/activity"
	activitydata "github.com/dearsprout/sprout/internal/features/activity/contract"
	prompt "github.com/dearsprout/sprout/internal/features/prompts"
	promptdata "github.com/dearsprout/sprout/internal/features/prompts/contract"
	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/job"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
)

type activityMonitorStore struct {
	targets []activitydata.ActivityTitleTarget
	titles  []string
}

func (s *activityMonitorStore) ActivityTitleTargets(context.Context) ([]activitydata.ActivityTitleTarget, error) {
	return s.targets, nil
}

func (s *activityMonitorStore) SetActivityTitle(_ context.Context, target activitydata.ActivityTitleTarget, title string) error {
	if len(s.targets) != 1 || target.ChangedAt != s.targets[0].ChangedAt || target.Generation != s.targets[0].Generation {
		return job.ErrLease
	}
	s.titles = append(s.titles, title)
	s.targets[0].PreviousTitle = title
	return nil
}

func TestActivityMonitorUpdatesFromSanitizedWorkAndDoesNothingWhenUnchanged(t *testing.T) {
	const workID, owner = "private-work-identifier", "private-worker-identifier"
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Model    string `json:"model"`
			Messages []struct {
				Content   string `json:"content"`
				Reasoning string `json:"reasoning_content"`
				Calls     []any  `json:"tool_calls"`
			} `json:"messages"`
			Tools []json.RawMessage `json:"tools"`
		}
		if err := decodeModelFixture(r.Body, &request); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if request.Model != "configured-child" || len(request.Messages) != 2 || len(request.Tools) != 2 {
			t.Errorf("invalid activity monitor request: %+v", request)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		for _, message := range request.Messages {
			if strings.Contains(message.Content, workID) || strings.Contains(message.Content, owner) || message.Reasoning != "" || len(message.Calls) != 0 {
				t.Errorf("private execution data reached monitor: %+v", message)
			}
		}
		var name, args, wantInput string
		switch requests.Add(1) {
		case 1:
			name, args, wantInput = "activity_monitor.set_activity_thread_subtitle", `{"title":"梳理兴趣方向"}`, "当前工作阶段：设置目标"
		case 2:
			name, args, wantInput = "activity_monitor.do_nothing", "{}", "当前工作阶段：创建文件\n上一条状态标题：梳理兴趣方向"
		case 3:
			// Provider failures keep the normal status and never retry the same phase.
			w.WriteHeader(http.StatusTooManyRequests)
			return
		default:
			t.Error("unexpected extra activity model request")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if got := request.Messages[1].Content; got != wantInput {
			t.Errorf("monitor context %q, want only %q", got, wantInput)
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"choices":[{"finish_reason":"tool_calls","message":{"role":"assistant","content":"ignored prose","reasoning_content":"ignored private reasoning","tool_calls":[{"id":"1","type":"function","function":{"name":%q,"arguments":%q}}]}}]}`, name, args)
	}))
	defer server.Close()
	now := time.Now()
	store := &activityMonitorStore{targets: []activitydata.ActivityTitleTarget{{WorkID: workID, Owner: owner,
		Generation: 1, ChangedAt: now, Activity: activitydata.AssistantSettingGoal}}}
	monitor := (&Runtime{entry: runtimetest.New(inference.New(inference.Config{Endpoint: server.URL, Model: "main", Models: []string{"configured-child"}}), nil).Run}).monitor().Titles(store, func(context.Context, string) (string, error) { return "configured-child", nil })
	monitor.Step(t.Context(), now)
	if requests.Load() != 0 {
		t.Fatal("unstable phase caused a model request")
	}
	store.targets[0].Stable = true
	monitor.Step(t.Context(), now.Add(time.Second))
	monitor.Step(t.Context(), now.Add(6*time.Second))
	if requests.Load() != 1 || len(store.titles) != 1 || store.titles[0] != "梳理兴趣方向" {
		t.Fatalf("unexpected title update: requests=%d titles=%v", requests.Load(), store.titles)
	}
	store.targets[0].ChangedAt = now.Add(7 * time.Second)
	store.targets[0].Activity = activitydata.AssistantCreatingFile
	monitor.Step(t.Context(), now.Add(8*time.Second))
	if requests.Load() != 2 || len(store.titles) != 1 {
		t.Fatalf("activity_monitor.do_nothing changed title: requests=%d titles=%v", requests.Load(), store.titles)
	}
	store.targets[0].ChangedAt = now.Add(13 * time.Second)
	store.targets[0].Activity = activitydata.ActivitySearchingWeb
	monitor.Step(t.Context(), now.Add(14*time.Second))
	monitor.Step(t.Context(), now.Add(20*time.Second))
	store.targets = nil
	monitor.Step(t.Context(), now.Add(21*time.Second))
	if requests.Load() != 3 || len(store.titles) != 1 || monitor.Pending() != 0 {
		t.Fatalf("failed or ended phase remained active: requests=%d titles=%v attempts=%d", requests.Load(), store.titles, monitor.Pending())
	}
}

func TestActivityTitleRejectsInvalidOutput(t *testing.T) {
	for _, args := range []string{
		`{"title":"https://example.com"}`, `{"title":"1234"}`, `{"title":"one two three four"}`,
		`{"title":"甲\n乙"}`, `{"title":"甲","extra":true}`, `{"title":"甲"} {}`, `{"title":""}`,
	} {
		if title := activity.ParseTitle(runagent.Assistant("", []rttool.Call{rttool.Call{ToolCall: llm.ToolCall{Arguments: args, Name: "activity_monitor.set_activity_thread_subtitle"}}}...)); title != "" {
			t.Fatalf("accepted title %q from %s", title, args)
		}
	}
}

type activityPromptRuntimeStore struct {
	Store
	*activityMonitorStore
}

func TestActivityMonitorCapturesEachObservationAndToolDescriptions(t *testing.T) {
	ids := []string{"activity/status-title", "tools/activity-monitor-set-activity-thread-subtitle", "tools/activity-monitor-do-nothing"}
	first, oldSnapshot := consumerPromptCatalog(t, "\nFIRST_OBSERVATION", ids...)
	second, _ := consumerPromptCatalog(t, "\nSECOND_OBSERVATION", ids...)
	type request struct {
		Messages []struct {
			Content string `json:"content"`
		} `json:"messages"`
		Tools []struct {
			Function struct {
				Description string `json:"description"`
			} `json:"function"`
		} `json:"tools"`
	}
	requests := make(chan request, 2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var input request
		if err := decodeModelFixture(r.Body, &input); err != nil {
			t.Error(err)
			w.WriteHeader(400)
			return
		}
		requests <- input
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"choices":[{"finish_reason":"tool_calls","message":{"role":"assistant","tool_calls":[{"id":"1","type":"function","function":{"name":"activity_monitor.do_nothing","arguments":"{}"}}]}}]}`)
	}))
	defer server.Close()
	r := newTestRuntime(&workStore{}, inference.Config{Endpoint: server.URL, Model: "fixture"}, nil, nil, nil, nil)
	r.store = &activityPromptRuntimeStore{Store: r.store, activityMonitorStore: &activityMonitorStore{targets: []activitydata.ActivityTitleTarget{{WorkID: "work", Generation: 1, ChangedAt: time.Now(), Activity: activitydata.AssistantSettingGoal, Stable: true}}}}
	for _, tc := range []struct {
		catalog *prompt.Catalog
		marker  string
	}{{first, "FIRST_OBSERVATION"}, {second, "SECOND_OBSERVATION"}} {
		r.SetPromptCatalog(tc.catalog)
		// Long-lived loop context may still carry an older work revision. Each
		// independent status observation must capture this instance's active bundle.
		ctx, cancel := context.WithCancel(prompt.WithSnapshot(t.Context(), oldSnapshot))
		done := make(chan struct{})
		go func() {
			defer close(done)
			r.RunActivityMonitor(ctx, func(context.Context, string) (string, error) { return "fixture", nil })
		}()
		select {
		case input := <-requests:
			if len(input.Messages) != 2 || !strings.Contains(input.Messages[0].Content, tc.marker) || len(input.Tools) != 2 {
				t.Errorf("observation did not capture active prompt: %+v", input)
			} else {
				for i, tool := range input.Tools {
					if tool.Function.Description != promptdata.Block(ids[2-i])+"\n"+tc.marker {
						t.Errorf("tool %d missed observation snapshot", i)
					}
				}
			}
		case <-time.After(5 * time.Second):
			t.Error("activity observation timed out")
		}
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("activity monitor did not stop")
		}
	}
}
