package tool

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/dearsprout/sprout/internal/runtime/hook"
	"github.com/dearsprout/sprout/internal/runtime/job/progress"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/shared/telemetry"
)

func TestToolProgressOnlyInsideAuthorizedExecution(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tracker := progress.New(progress.Snapshot{}, nil)
		var logs bytes.Buffer
		ctx := telemetry.WithLogger(progress.With(t.Context(), tracker), slog.New(slog.NewTextHandler(&logs, nil)))
		reg := NewRegistry()
		err := reg.Register(Definition{Tool: llm.Tool{Name: "file.write", Parameters: []byte("{}")}, Version: "v1", Annotations: Annotations{Idempotent: true}, Handler: func(c context.Context, a Action) (Result, error) {
			if v := tracker.Snapshot().Current; v.Kind != progress.Tool || v.Tool != "file.write" || progress.CallID(c) != "one" {
				t.Fatal(v)
			}
			time.Sleep(5 * time.Second)
			return Result{Text: "SECRET-RESULT", IsError: true}, nil
		}})
		if err != nil {
			t.Fatal(err)
		}
		ex := NewExecutor(reg, nil)
		c := Call{ToolCall: llm.ToolCall{ID: "one", Name: "file.write", Arguments: `{"text":"SECRET-ARGS"}`}, Version: "v1"}
		chain := Chain{Allowed: []string{"file.write"}, Authorize: []Authorizer{func(context.Context, Action) (hook.Decision, error) {
			return hook.Decision{Verdict: hook.Wait, Ref: "one"}, nil
		}}}
		if v, err := ex.Execute(ctx, c, chain); err != nil || v.WaitKind != "approval" || logs.Len() != 0 {
			t.Fatal(v, err)
		}
		chain.Authorize[0] = func(context.Context, Action) (hook.Decision, error) { return hook.Decision{Verdict: hook.Allow}, nil }
		if _, err = ex.Execute(ctx, c, chain); err != nil {
			t.Fatal(err)
		}
		s := tracker.Snapshot()
		if s.Current.Kind == progress.Tool || s.History[0].Duration != 5000 {
			t.Fatal(s)
		}
		raw := logs.String()
		if strings.Contains(raw, "SECRET") || strings.Count(raw, "call_id=one") != 2 || !strings.Contains(raw, "result=failed") || !strings.Contains(raw, "duration_ms=5000") {
			t.Fatal(raw)
		}
	})
}
