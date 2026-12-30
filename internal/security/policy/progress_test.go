package policy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/dearsprout/sprout/internal/bootstrap/testdata/runtimetest"
	productsecurity "github.com/dearsprout/sprout/internal/features/safeguards"
	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
	retry "github.com/dearsprout/sprout/internal/runtime/agent/retry"
	"github.com/dearsprout/sprout/internal/runtime/job/progress"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	guard "github.com/dearsprout/sprout/internal/security/material"
	"github.com/dearsprout/sprout/internal/shared/telemetry"
)

func TestProviderProgressDuringGuardedStream(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var logs bytes.Buffer
		ctx := telemetry.WithLogger(t.Context(), slog.New(slog.NewJSONHandler(&logs, nil)))
		ctx = telemetry.With(ctx, "work_id", "w", "session_id", "s")
		tracker := progress.New(progress.Snapshot{}, nil)
		ctx = progress.With(ctx, tracker)
		progress.Phase(ctx, "规划")
		published := false
		next := modelFunc(func(c context.Context, _ llm.Request, s llm.StreamSink) (runagent.Item, error) {
			report := llm.Progress(c)
			if tracker.Snapshot().Current.Kind != progress.WaitingModel {
				t.Fatal(tracker.Snapshot())
			}
			time.Sleep(guard.NoDataWarning + time.Second)
			for range 12 {
				report(llm.StreamProgress{ThinkingChars: 3000})
				time.Sleep(25 * time.Second)
			}
			v := tracker.Snapshot().Current
			if v.Kind != progress.Thinking || v.Thinking != 36000 || time.Since(v.Started) != 300*time.Second || time.Since(v.LastData) != 25*time.Second {
				t.Fatal(v)
			}
			report(llm.StreamProgress{Arguments: true, Tool: "file.write", OutputChars: 10000})
			report(llm.StreamProgress{Arguments: true, Tool: "file.write", OutputChars: 50000})
			if v = tracker.Snapshot().Current; v.Kind != progress.Arguments || v.Tool != "file.write" || v.Output != 60000 || v.Phase != "规划" {
				t.Fatal(v)
			}
			report(llm.StreamProgress{OutputChars: 2})
			if err := s.Send(llm.StreamEvent{Kind: llm.TextDelta, Text: "公开"}); err != nil {
				t.Fatal(err)
			}
			if published || tracker.Snapshot().Current.Kind != progress.Output {
				t.Fatal("unreviewed text delivered")
			}
			out := runagent.Text("assistant", "公开")
			out.Message.Parts = append(out.Message.Parts, llm.Part{Type: "reasoning", Text: "PRIVATE-THOUGHT"})
			return out, nil
		})
		reviews := safeService(t, nil)
		m := guard.GuardedModel{Next: next, Guard: testReview(reviews), Materials: productsecurity.Materials{}}
		_, err := m.Complete(ctx, llm.Request{System: "PRIVATE-PROMPT", Model: "test/fake"}, func(e llm.StreamEvent) error {
			if tracker.Snapshot().Current.Kind != progress.OutputReview || e.Text != "公开" {
				t.Fatal(e)
			}
			published = true
			return nil
		})
		if err != nil || !published {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(tracker.Snapshot())
		out := logs.String()
		if strings.Contains(out+string(raw), "PRIVATE") || strings.Count(out, "provider first response") != 1 || strings.Count(out, "provider inference progress") != 13 || strings.Count(out, `"level":"WARN"`) != 1 || !strings.Contains(out, `"latency_ms":91000`) || !strings.Contains(out, `"thinking_chars":36000`) {
			t.Fatal(out)
		}
	})
}

func TestSilentStreamTimeoutAndRateLimitRecovery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var logs bytes.Buffer
		ctx := telemetry.WithLogger(t.Context(), slog.New(slog.NewJSONHandler(&logs, nil)))
		attempts := 0
		var waiting []progress.Step
		tracker := progress.New(progress.Snapshot{}, func(s progress.Snapshot, change bool) {
			if change && s.Current.Kind == progress.Retry {
				waiting = append(waiting, s.Current)
			}
		})
		ctx = progress.With(ctx, tracker)
		next := modelFunc(func(c context.Context, _ llm.Request, _ llm.StreamSink) (runagent.Item, error) {
			attempts++
			if tracker.Snapshot().Current.Retry != attempts-1 {
				t.Fatal(tracker.Snapshot())
			}
			switch attempts {
			case 1:
				llm.Progress(c)(llm.StreamProgress{ThinkingChars: 8})
				<-c.Done()
				return runagent.Item{}, c.Err()
			case 2:
				return runagent.Item{}, &llm.HTTPError{StatusCode: 429, RetryAfter: 4 * time.Second}
			default:
				llm.Progress(c)(llm.StreamProgress{OutputChars: 1})
				return runagent.Text("assistant", "好"), nil
			}
		})
		m := guard.GuardedModel{Next: next, Guard: testReview(safeService(t, nil)), Materials: productsecurity.Materials{}}
		start := time.Now()
		runner := runtimetest.New(m, nil)
		a := runagent.Agent{
			ID: "test", Model: runagent.Model{Ref: "test/fake", Timeout: 10 * time.Minute},
			Budget: runagent.Budget{MaxSteps: 1, Retries: retry.RetryPolicy{retry.RetryProvider: 2}},
		}
		in := runagent.RunInput{RunID: "test", Volatile: true}
		_, err := runner.Run(ctx, &a, in, nil)
		if err != nil || attempts != 3 || time.Since(start) != 10*time.Minute+4250*time.Millisecond || len(waiting) != 2 || waiting[0].Reason != "timeout" || waiting[1].Reason != "rate_limit" || waiting[1].Resume.Sub(waiting[1].Started) != 4*time.Second {
			t.Fatal(err, attempts, waiting)
		}
		out := logs.String()
		if !strings.Contains(out, `"level":"WARN"`) || !strings.Contains(out, `"error_kind":"timeout"`) || strings.Count(out, "inference retry scheduled") != 2 || tracker.Snapshot().Calls != 3 {
			t.Fatal(out)
		}
		// A parent cancellation is never a fresh deadline.
		stopped, cancel := context.WithCancel(ctx)
		cancel()
		_, err = runner.Run(stopped, &a, in, nil)
		if !errors.Is(err, context.Canceled) || attempts != 3 {
			t.Fatal(err)
		}
	})
}

func TestShortInferenceNoPeriodicLogs(t *testing.T) {
	var logs bytes.Buffer
	ctx := telemetry.WithLogger(t.Context(), slog.New(slog.NewJSONHandler(&logs, nil)))
	m := guard.GuardedModel{Next: modelFunc(func(c context.Context, _ llm.Request, _ llm.StreamSink) (runagent.Item, error) {
		for range 500 {
			llm.Progress(c)(llm.StreamProgress{ThinkingChars: 1})
		}
		return runagent.Text("assistant", "好"), nil
	}), Guard: testReview(safeService(t, nil)), Materials: productsecurity.Materials{}}
	if _, err := m.Complete(ctx, llm.Request{}, nil); err != nil {
		t.Fatal(err)
	}
	if out := logs.String(); strings.Count(out, "provider first response") != 1 || strings.Count(out, "provider inference started") != 1 || strings.Contains(out, "inference progress") {
		t.Fatal(out)
	}
}

func TestObservationLogsUseEffectiveThinkingAndKeepPartialCounts(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var logs bytes.Buffer
		ctx := telemetry.WithLogger(t.Context(), slog.New(slog.NewJSONHandler(&logs, nil)))
		provider := modelFunc(func(c context.Context, q llm.Request, _ llm.StreamSink) (runagent.Item, error) {
			llm.Progress(c)(llm.StreamProgress{OutputChars: 7})
			time.Sleep(31 * time.Second)
			if q.Model == "fixed" {
				return runagent.Item{}, context.DeadlineExceeded
			}
			return runagent.Text("assistant", "PRIVATE"), nil
		})
		client, err := llm.NewClient(map[string]llm.ProviderRegistration{"p": {Provider: provider, Models: []llm.ModelSpec{
			{Name: "vision", Thinking: []llm.ThinkingMode{"default", "disabled"}}, {Name: "fixed"},
		}}})
		if err != nil {
			t.Fatal(err)
		}
		m := guard.GuardedModel{Next: client, Guard: testReview(safeService(t, nil)), Materials: productsecurity.Materials{}}
		for _, tc := range []struct{ name, model, mode string }{{"review", "vision", "disabled"}, {"visual-check", "fixed", "default"}} {
			logs.Reset()
			q := llm.Request{Model: "p/" + tc.model, System: "PRIVATE-PROMPT", Thinking: llm.ThinkingDisabled, Messages: []llm.Message{llm.Text("user", "PRIVATE-SOURCE")}}
			_, err := m.Complete(telemetry.With(ctx, "observation", tc.name), q, nil)
			if tc.model == "fixed" && !errors.Is(err, context.DeadlineExceeded) || tc.model == "vision" && err != nil || strings.Contains(logs.String(), "PRIVATE") {
				t.Fatal(err, logs.String())
			}
			seen := map[string]bool{}
			for _, line := range strings.Split(strings.TrimSpace(logs.String()), "\n") {
				var fields map[string]any
				if err := json.Unmarshal([]byte(line), &fields); err != nil {
					t.Fatal(err)
				}
				msg := fields["msg"].(string)
				if !strings.HasPrefix(msg, "provider ") {
					continue
				}
				seen[msg] = true
				if fields["observation"] != tc.name || fields["thinking_requested"] != "disabled" || fields["thinking_effective"] != tc.mode || fields["duration_ms"] == nil || fields["output_chars"] == nil || msg != "provider inference started" && fields["output_chars"] != float64(7) {
					t.Fatal(line)
				}
			}
			for _, msg := range []string{"provider inference started", "provider first response", "provider inference progress", "provider inference finished"} {
				if !seen[msg] {
					t.Fatal(msg, logs.String())
				}
			}
		}
	})
}
