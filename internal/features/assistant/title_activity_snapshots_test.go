package assistant

import (
	activitydata "github.com/dearsprout/sprout/internal/features/activity/contract"

	workdata "github.com/dearsprout/sprout/internal/features/work/contract"

	"context"
	"encoding/json"
	"fmt"
	"github.com/dearsprout/sprout/internal/runtime/agent"
	"strings"
	"testing"
	"time"

	prompt "github.com/dearsprout/sprout/internal/features/prompts"
)

type round37TitleStore struct {
	Store
	raw   json.RawMessage
	title string
}

func (s *round37TitleStore) SideChatNeedsTitle(context.Context, workdata.Work) (bool, error) {
	return true, nil
}
func (s *round37TitleStore) GiveSideChatModelTitle(_ context.Context, _ workdata.Work, title string) error {
	s.title = title
	return nil
}
func (s *round37TitleStore) WorkPrompts(_ context.Context, sid, wid string) (json.RawMessage, error) {
	if sid != "s" || wid != "w" {
		return nil, fmt.Errorf("wrong work binding")
	}
	return s.raw, nil
}
func (s *round37TitleStore) PinWorkPrompts(context.Context, workdata.Work, json.RawMessage) (json.RawMessage, error) {
	return nil, fmt.Errorf("title must not re-pin")
}

func TestRound37IndependentTitleUsesWorkSnapshot(t *testing.T) {
	_, old := consumerPromptCatalog(t, "\nINDEPENDENT_OLD_TITLE", "session/title")
	current, newSnapshot := consumerPromptCatalog(t, "\nINDEPENDENT_NEW_TITLE", "session/title")
	raw, err := json.Marshal(old)
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	r := readerContextRuntime(t, func(system, input string) string {
		calls++
		if !strings.Contains(system, "INDEPENDENT_OLD_TITLE") || strings.Contains(system, "INDEPENDENT_NEW_TITLE") {
			t.Error("title drifted to active context")
		}
		return "Saved title"
	})
	s := &round37TitleStore{Store: r.store, raw: raw}
	r.store = s
	r.SetPromptCatalog(current)
	work := workdata.Work{Submission: workdata.Submission{ID: "w", SessionID: "s", Kind: "chat", Model: "fixture", Text: "caption"}}
	r.titleSideChat(prompt.WithSnapshot(t.Context(), newSnapshot), work)
	if calls != 1 || s.title != "Saved title" {
		t.Fatalf("calls=%d title=%q", calls, s.title)
	}
	s.raw = json.RawMessage(`{"version":1}`)
	r.titleSideChat(t.Context(), work)
	if calls != 1 {
		t.Fatal("corrupt snapshot reached title model")
	}
}

type round37FeedStore struct {
	Store
	finishes int
}

func (s *round37FeedStore) ClaimActivityMonitor(context.Context, time.Duration) (activitydata.Observation, error) {
	return activitydata.Observation{Kind: activitydata.ThreadSummary}, nil
}
func (s *round37FeedStore) FinishActivityMonitor(context.Context, activitydata.Observation, *activitydata.Summary) error {
	s.finishes++
	return nil
}
func TestRound37IndependentActivityFeedFreshCapture(t *testing.T) {
	first, old := consumerPromptCatalog(t, "\nINDEPENDENT_FIRST", "activity/thread")
	second, _ := consumerPromptCatalog(t, "\nINDEPENDENT_SECOND", "activity/thread")
	calls := 0
	r := readerContextRuntime(t, func(system, input string) string {
		calls++
		expected := "INDEPENDENT_FIRST"
		if calls == 2 {
			expected = "INDEPENDENT_SECOND"
		}
		if !strings.Contains(system, expected) {
			t.Errorf("observation used stale context: %s", system)
		}
		return `{"title":"核对来源","subtitle":"核对材料","status_title":"正在检索"}`
	})
	s := &round37FeedStore{Store: r.store}
	r.store = s
	for _, catalog := range []*prompt.Catalog{first, second} {
		r.SetPromptCatalog(catalog)
		if err := r.MonitorActivityOnce(prompt.WithSnapshot(t.Context(), old), func(context.Context, string) (string, error) { return "fixture", nil }); err != nil {
			t.Fatal(err)
		}
	}
	if calls != 2 || s.finishes != 2 {
		t.Fatalf("calls=%d finishes=%d", calls, s.finishes)
	}
}

func TestActivityFeedUsesSummaryDefinitionAndBudget(t *testing.T) {
	for _, timeout := range []time.Duration{3 * time.Second, 30 * time.Second} {
		r := &Runtime{store: &round37FeedStore{}}
		r.SetAgents(func() Registry {
			return Registry{"activity": {Agent: agent.Agent{Model: agent.Model{Ref: "summary/mini", Timeout: timeout}}}}
		})
		observed := false
		r.entry = func(ctx context.Context, a *agent.Agent, _ agent.RunInput, _ agent.EventSink) (agent.RunResult, error) {
			deadline, ok := ctx.Deadline()
			if !ok || time.Until(deadline) < timeout-time.Second || time.Until(deadline) > timeout || a.Model.Ref != "summary/mini" {
				t.Fatalf("model=%v deadline=%v", a.Model, time.Until(deadline))
			}
			observed = true
			return agent.RunResult{Final: []agent.Item{agent.Text("assistant", `{"title":"核对来源","subtitle":"核对材料","status_title":"正在检索"}`)}}, nil
		}
		err := r.MonitorActivityOnce(t.Context(), func(context.Context, string) (string, error) { t.Fatal("used background model"); return "", nil })
		if err != nil || !observed {
			t.Fatal(err)
		}
	}
}
