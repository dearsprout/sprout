package editorial

import (
	"context"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	feeddata "github.com/dearsprout/sprout/internal/features/feed/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/agent"
)

type tasteStore struct{ Store }

func (tasteStore) FeedTaste(context.Context, workdata.Work, int64) (feeddata.TasteSnapshot, error) {
	return feeddata.TasteSnapshot{
		Input:  feeddata.TasteInput{Observations: []feeddata.TasteObservation{{ID: "obs"}}},
		Result: []feeddata.TasteNote{{Subject: "previous-topic"}},
	}, nil
}

func (tasteStore) FeedPreferences(context.Context) (feeddata.Preferences, error) {
	return feeddata.Preferences{}, nil
}

func (tasteStore) SaveDesk(ctx context.Context, _ workdata.Work, _ feeddata.Desk) error {
	return ctx.Err()
}

func TestTasteTimeoutContinuesScheduledPulse(t *testing.T) {
	for _, tc := range []struct {
		runtime        string
		template, want time.Duration
	}{
		{"", 90 * time.Second, 30 * time.Second},
		{"builtin", 90 * time.Second, 30 * time.Second},
		{"builtin", 20 * time.Second, 20 * time.Second},
		{"codex", 0, 90 * time.Second},
		{"acp", 30 * time.Second, 90 * time.Second},
	} {
		t.Run(tc.runtime+"/"+tc.want.String(), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r := deskService(nil)
				r.Store = tasteStore{}
				r.Named = func(_ context.Context, name string) agent.Agent {
					return agent.Agent{ID: name, Model: agent.Model{Runtime: tc.runtime, Ref: name, Timeout: tc.template}}
				}
				var roles []string
				r.Entry = func(ctx context.Context, a *agent.Agent, in agent.RunInput, _ agent.EventSink) (agent.RunResult, error) {
					roles = append(roles, a.ID)
					deadline, ok := ctx.Deadline()
					if !ok || time.Until(deadline) != FeedStageBudget || ctx.Err() != nil {
						t.Fatalf("%s stage budget %v", a.ID, time.Until(deadline))
					}
					switch a.ID {
					case "taste_editor":
						if a.Model.Timeout != tc.want || a.Model.Runtime != tc.runtime || a.Budget.MaxAttempts != 2 || len(a.Budget.Retries) != 0 {
							t.Fatal(a.Model, a.Budget)
						}
						time.Sleep(a.Model.Timeout)
						return agent.RunResult{}, context.DeadlineExceeded
					case "pulse_picker":
						if !strings.Contains(in.Input[0].Text(), "previous-topic") {
							t.Fatal("lost existing notes after timeout")
						}
						return agent.RunResult{Structured: encoded(map[string]string{"reason": "no_new_story"})}, nil
					}
					t.Fatalf("unexpected role %s", a.ID)
					return agent.RunResult{}, nil
				}
				plan := feeddata.Plan{Trigger: feeddata.TriggerScheduled, ScheduledLane: feeddata.LanePulse, Prompt: "RSS: https://publisher.example/updates"}
				var run FeedGeneration
				err := r.GenerateFeed(t.Context(), workdata.Work{Submission: workdata.Submission{ID: "job"}}, &feeddata.Desk{}, plan, &run)
				if err != nil || !slices.Equal(roles, []string{"taste_editor", "pulse_picker"}) || !run.TastePrepared || !run.Picked || !slices.Contains(run.Warnings, "taste_preparation_failed") || run.TerminalReason != "no_new_story" {
					t.Fatal(err, roles, run)
				}
			})
		})
	}
}
