package assistant

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/capabilities/connector"
	"github.com/dearsprout/sprout/internal/capabilities/web"
	"github.com/dearsprout/sprout/internal/features/ideas/daily"
	data "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	"github.com/dearsprout/sprout/internal/features/proactivity/observer"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/agent/observation"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/shared/record"
)

type reuseStore struct {
	*proactivePipelineStore
	invalidate bool
}

func (s *reuseStore) ValidateProactiveSources(_ context.Context, _ workdata.Work, p data.Packet) error {
	if s.invalidate && p.CapabilityResearch != nil {
		s.invalidate = false
		return record.ErrConflict
	}
	return nil
}

func TestDailyResearchReuseAndModelBudget(t *testing.T) {
	for _, mode := range []string{"paired", "catchup", "foreign_session", "revoked", "deleted_or_forgotten"} {
		t.Run(mode, func(t *testing.T) {
			p, proposal, selection, w := proactivePipelineFixture()
			p.ConnectorDefinitions = []connector.ResearchDefinition{{ID: "fixture", Name: "fixture"}}
			store := &reuseStore{proactivePipelineStore: &proactivePipelineStore{packet: p, paired: mode == "paired"}}
			r := legacyProactivityRuntime(t, func(system, body string) string {
				switch {
				case system == observer.ProactiveResearchPrompt(t.Context()):
					return `{"topicIds":[]}`
				case strings.HasPrefix(system, observer.ProactivePreparePrompt(t.Context())), strings.HasPrefix(system, daily.ProactiveIdeaPreparePrompt(t.Context())):
					return proactiveJSON(t, proposal)
				case system == observer.ProactiveSelectPrompt(t.Context()):
					chat := selection
					chat.IdeaKeys = nil
					return proactiveJSON(t, chat)
				case system == daily.ProactiveDailySelectPrompt(t.Context()):
					if !store.paired {
						selection.Keys = nil
					}
					return proactiveJSON(t, selection)
				}
				t.Fatal("unexpected model step")
				return "{}"
			})
			r.store = store
			base := r.Observer()
			base.Search = web.SearchFunc(func(context.Context, web.Query) (web.Response, error) {
				t.Fatal("unexpected network")
				return web.Response{}, nil
			})
			observe := base.Observe
			var calls []string
			base.Observe = func(ctx context.Context, role string, task observation.Task) (llm.Response, error) {
				category := llm.Category(ctx)
				owner, step, _ := strings.Cut(category, ".")
				var want llm.ThinkingMode
				if step == "local-query" || step == "capability-query" || step == "research-select" {
					want = llm.ThinkingDisabled
				}
				if owner != role || task.Thinking != want {
					t.Fatalf("wrong role or thinking: %s %s %v", role, category, task.Thinking)
				}
				calls = append(calls, category)
				return observe(ctx, role, task)
			}
			if err := base.Execute(t.Context(), w); err != nil {
				t.Fatal(err)
			}
			research := []string{"local-query", "local-user", "local-goals", "capability-query", "research-select"}
			want := []string{}
			for _, s := range research {
				want = append(want, "proactivity."+s)
			}
			want = append(want, "proactivity.prepare")
			if !store.paired {
				want = append(want, "proactivity.select")
				store.transferred = store.checkpoints[len(store.checkpoints)-1]
				store.packet.ObservedAt = p.ObservedAt.Add(24 * time.Hour)
				switch mode {
				case "foreign_session":
					var old observer.ProactiveCheckpoint
					if err := json.Unmarshal(store.transferred, &old); err != nil {
						t.Fatal(err)
					}
					old.Packet.SessionID = "another"
					store.transferred = json.RawMessage(proactiveJSON(t, old))
				case "revoked":
					store.packet.ResearchEpoch++
				case "deleted_or_forgotten":
					store.invalidate = true
				}
				if mode != "catchup" {
					for _, s := range research {
						want = append(want, "ideas."+s)
					}
				}
			}
			w.Kind, w.ID = "ideas", "daily"
			if err := daily.New(base).Execute(t.Context(), w); err != nil {
				t.Fatal(err)
			}
			want = append(want, "ideas.idea-prepare", "ideas.idea-review", "ideas.select")
			if !reflect.DeepEqual(calls, want) || store.finishedWorkID != w.ID || store.invalidate || store.failure != "" {
				t.Fatalf("got %v want %v, failure=%q", calls, want, store.failure)
			}
			if !store.paired && len(store.finishedProposal.Opportunities) > 0 {
				t.Fatal("replayed already selected chat draft")
			}
			t.Logf("%d calls %v", len(calls), calls)
		})
	}
}
