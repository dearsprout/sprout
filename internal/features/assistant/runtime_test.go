package assistant

import (
	"github.com/dearsprout/sprout/internal/runtime/job"

	workdata "github.com/dearsprout/sprout/internal/features/work/contract"

	"context"
	"encoding/json"
	"errors"

	inference "github.com/dearsprout/sprout/internal/adapters/model"

	"strings"
	"testing"
	"time"

	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
)

type recoveringStore struct {
	workStore
	claims     int
	failed     chan string
	result     chan string
	checkpoint json.RawMessage
}

func (s *recoveringStore) Claim(context.Context, string, time.Duration) (workdata.Work, error) {
	s.claims++
	switch s.claims {
	case 1, 2, 3:
		return workdata.Work{}, errors.New("temporary database connection loss")
	case 4:
		return workdata.Work{Submission: workdata.Submission{ID: "bad"}, Work: job.Work[workdata.Resume]{Failures: maxWorkFailures}}, nil
	case 5:
		return workdata.Work{Submission: workdata.Submission{ID: "good"}, Work: job.Work[workdata.Resume]{Generation: 12, Resume: fixtureResume(s.checkpoint)}}, nil
	default:
		return workdata.Work{}, job.ErrNoWork
	}
}

func (s *recoveringStore) Finish(_ context.Context, work workdata.Work, result, failure string) error {
	if work.ID == "bad" {
		s.failed <- failure
	} else {
		s.result <- result
	}
	return nil
}

func TestWorkersRecoverWithoutStoppingService(t *testing.T) {
	checkpoint, err := json.Marshal(runFixture{
		Version: 1, System: "personal assistant", Final: "recovered reply",
		Messages: []runagent.Item{runagent.Text("user", "test input")},
	})
	if err != nil {
		t.Fatal(err)
	}
	store := &recoveringStore{failed: make(chan string, 1), result: make(chan string, 1), checkpoint: checkpoint}
	r := newTestRuntime(store, inference.Config{}, nil, nil, nil, nil)
	r.workers, r.poll = 1, time.Millisecond
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- r.Run(ctx) }()
	select {
	case outcome := <-store.result:
		if outcome != "recovered reply" {
			t.Fatalf("reply = %q", outcome)
		}
	case <-ctx.Done():
		t.Fatal("worker did not recover")
	}
	if failure := <-store.failed; failure == "" {
		t.Fatal("failed work was not settled")
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestWorkFailureLimitPreservesCheckpointResults(t *testing.T) {
	for _, tc := range []struct {
		name, final, effect string
		uncertain           bool
		bad                 bool
	}{
		{name: "saved final", final: "already finished"},
		{name: "confirmed effect", effect: `connector.write {"private":"secret"}`},
		{name: "uncertain effect", uncertain: true},
		{name: "confirmed and uncertain effects", effect: "reminder R was created", uncertain: true},
		{name: "damaged checkpoint", bad: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cp := runFixture{Version: 1, System: "personal assistant", Final: tc.final,
				Messages: []runagent.Item{runagent.Text("user", "test input")}}
			if tc.effect != "" {
				cp.Effects = []string{tc.effect}
			}
			if tc.uncertain {
				cp.BeginTool("pending-tool", true)
				cp.Pending = []rttool.Call{rttool.Call{ToolCall: llm.ToolCall{ID: cp.ToolInFlight, Name: "cron.create"}}}
			}
			if tc.bad {
				cp.Version = 0
			}
			blob, err := json.Marshal(cp)
			if err != nil {
				t.Fatal(err)
			}
			store := &workStore{}
			r := newTestRuntime(store, inference.Config{}, nil, nil, nil, nil)
			if err := r.execute(t.Context(), workdata.Work{Work: job.Work[workdata.Resume]{Failures: maxWorkFailures, Resume: fixtureResume(blob)}}); err != nil {
				t.Fatal(err)
			}
			if tc.bad {
				if store.failure == "" || store.result != "" {
					t.Fatalf("invalid checkpoint disposition = %q, %q", store.failure, store.result)
				}
				return
			}
			if (store.failure != "") != (tc.final == "") || !strings.Contains(store.result, tc.final) || tc.effect != "" && (!strings.Contains(store.result, "部分操作已经完成") || strings.Contains(store.result, tc.effect) || strings.Contains(store.result, "connector.write") || strings.Contains(store.result, "secret")) {
				t.Fatalf("confirmed outcome = %q, failure = %q", store.result, store.failure)
			}
			if tc.uncertain && !strings.Contains(store.result, "有操作已开始执行，结果尚未确认") {
				t.Fatalf("result omitted unknown tool outcome: %q", store.result)
			}
		})
	}
}

type failingCheckpointStore struct {
	workStore
	recorded, claims int
	stageErr         error
	stop             context.CancelFunc
}

func (s *failingCheckpointStore) Claim(_ context.Context, _ string, _ time.Duration) (workdata.Work, error) {
	s.claims++
	if s.claims > 1 && errors.Is(s.stageErr, job.ErrLease) {
		s.stop()
		return workdata.Work{}, job.ErrNoWork
	}
	return workdata.Work{Submission: workdata.Submission{ID: "work"}, Work: job.Work[workdata.Resume]{Generation: int64(s.claims), Failures: s.recorded}}, nil
}

func (s *failingCheckpointStore) recordTrace(ctx context.Context, _ workdata.Work, _ runFixture) error {
	if errors.Is(s.stageErr, context.Canceled) {
		s.stop()
		return ctx.Err()
	}
	return s.stageErr
}

func (s *failingCheckpointStore) RecordWorkFailure(context.Context, workdata.Work) error {
	s.recorded++
	return nil
}

func (s *failingCheckpointStore) Finish(ctx context.Context, work workdata.Work, result, failure string) error {
	defer s.stop()
	return s.workStore.Finish(ctx, work, result, failure)
}

func TestWorkerCountsOnlyExecutionFailures(t *testing.T) {
	for _, tc := range []struct {
		name   string
		err    error
		record int
		claims int
	}{
		{"checkpoint write failure", errors.New("checkpoint cannot be written"), maxWorkFailures, maxWorkFailures + 1},
		{"lease lost", job.ErrLease, 0, 2},
		{"normal shutdown", context.Canceled, 0, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			store := &failingCheckpointStore{stageErr: tc.err, stop: cancel}
			r := newTestRuntime(store, inference.Config{}, nil, nil, nil, nil)
			r.poll = time.Millisecond
			r.worker(ctx, "owner")
			if store.recorded != tc.record || store.claims != tc.claims {
				t.Fatalf("recorded failures = %d, claims = %d", store.recorded, store.claims)
			}
			if tc.record > 0 && store.failure == "" {
				t.Fatal("work did not reach a failure state")
			}
		})
	}
}
