package assistant

import (
	schedulesdata "github.com/dearsprout/sprout/internal/features/schedules/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"

	"context"
	"encoding/json"
	"fmt"

	inference "github.com/dearsprout/sprout/internal/adapters/model"
	skills "github.com/dearsprout/sprout/internal/capabilities/skill"

	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const (
	dispatchReadCall = `{"id":"read-1","type":"function","function":{"name":"skill.read","arguments":"{\"id\":\"private-guide\",\"path\":\"notes.md\"}"}}`
	dispatchCronCall = `{"id":"c1","type":"function","function":{"name":"cron.create","arguments":"{\"title\":\"Reading\",\"summary\":\"\",\"body\":\"A reminder\",\"delay_seconds\":60}"}}`
)

type skillDispatchStore struct {
	*workStore
	afterCheckpoint func(runFixture) error
	duringRenew     func() error
	taskCalls       int
}

func (s *skillDispatchStore) recordTrace(ctx context.Context, work workdata.Work, body runFixture) error {
	if err := s.workStore.recordTrace(ctx, work, body); err != nil {
		return err
	}
	if s.afterCheckpoint != nil {
		return s.afterCheckpoint(s.last)
	}
	return nil
}

func (s *skillDispatchStore) Renew(ctx context.Context, work workdata.Work, lease time.Duration) error {
	if err := s.workStore.Renew(ctx, work, lease); err != nil {
		return err
	}
	if s.duringRenew != nil {
		return s.duringRenew()
	}
	return nil
}

func (s *skillDispatchStore) CreateTask(ctx context.Context, task schedulesdata.Task) (schedulesdata.Task, error) {
	s.taskCalls++
	return s.workStore.CreateTask(ctx, task)
}

func grantDispatchSkill(t *testing.T, catalogue *skills.Catalog) skills.View {
	t.Helper()
	views, err := catalogue.List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, view := range views {
		if view.ID == "private-guide" {
			granted, err := catalogue.Update(t.Context(), view.ID, skills.Change{
				Version: view.Version, Revision: view.Revision, Capability: "local_resources", Granted: true,
			})
			if err != nil || !granted.Available {
				t.Fatalf("grant private skill: %+v, %v", granted, err)
			}
			return granted
		}
	}
	t.Fatal("private-guide is missing from the fixture")
	return skills.View{}
}

func revokeDispatchSkill(ctx context.Context, catalogue *skills.Catalog, grant skills.View) error {
	_, err := catalogue.Update(ctx, grant.ID, skills.Change{
		Version: grant.Version, Revision: grant.Revision, Capability: "local_resources",
	})
	return err
}

func dispatchProvider(t *testing.T, calls ...string) (inference.Config, *atomic.Int32) {
	t.Helper()
	requests := new(atomic.Int32)
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch requests.Add(1) {
		case 1:
			replyLoadNamespaces(w, "skill", "cron")
			return
		case 2:
			fmt.Fprintf(w, `{"choices":[{"finish_reason":"tool_calls","message":{"role":"assistant","tool_calls":[%s]}}]}`, strings.Join(calls, ","))
			return
		}
		fmt.Fprint(w, `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"Unexpected next round"}}]}`)
	}))
	t.Cleanup(provider.Close)
	return inference.Config{Endpoint: provider.URL, Model: "fixture"}, requests
}

func TestSkillRevocationDuringModelDispatchCheckpoint(t *testing.T) {
	catalogue, _ := skillFixture(t)
	grant := grantDispatchSkill(t, catalogue)
	store := &skillDispatchStore{workStore: &workStore{}}
	revoked := false
	store.afterCheckpoint = func(cp runFixture) error {
		if revoked || !cp.Active || cp.SkillUses[grant.ID] != grant.Version {
			return nil
		}
		last := cp.Messages[len(cp.Messages)-1]
		if last.Role != "tool" || !strings.Contains(last.Text(), "Private attachment sentinel") {
			return fmt.Errorf("the pending model request did not contain the authorized attachment")
		}
		revoked = true
		return revokeDispatchSkill(t.Context(), catalogue, grant)
	}
	config, requests := dispatchProvider(t, dispatchReadCall)
	run := newTestRuntime(store, config, catalogue, nil, nil, nil)
	work := workdata.Work{Submission: workdata.Submission{ID: "w", SessionID: "s", Kind: "chat", Text: "Use the guide"}}
	if err := run.execute(t.Context(), work); err != nil {
		t.Fatal(err)
	}
	if !revoked || requests.Load() != 2 || store.result != "" || store.failure != skills.ErrUnavailable.Error() {
		t.Fatalf("revoked=%v, model requests=%d, result=%q, failure=%q", revoked, requests.Load(), store.result, store.failure)
	}
}

func TestSkillRevocationDuringSideEffectLeaseRenewal(t *testing.T) {
	catalogue, _ := skillFixture(t)
	grant := grantDispatchSkill(t, catalogue)
	store := &skillDispatchStore{workStore: &workStore{}}
	revoked := false
	store.duringRenew = func() error {
		if revoked {
			return nil
		}
		if store.last.SkillUses[grant.ID] != grant.Version {
			return fmt.Errorf("reminder renewal did not follow the authorized attachment read")
		}
		revoked = true
		return revokeDispatchSkill(t.Context(), catalogue, grant)
	}
	config, requests := dispatchProvider(t, dispatchReadCall, dispatchCronCall)
	run := newTestRuntime(store, config, catalogue, nil, nil, nil)
	work := workdata.Work{Submission: workdata.Submission{ID: "w", SessionID: "s", Kind: "chat", Text: "Use the guide and set a reminder"}}
	if err := run.execute(t.Context(), work); err != nil {
		t.Fatal(err)
	}
	if !revoked || requests.Load() != 2 || store.taskCalls != 0 || len(store.confirmed) != 0 {
		t.Fatalf("revoked=%v, model requests=%d, reminder calls=%d, confirmed reminders=%d",
			revoked, requests.Load(), store.taskCalls, len(store.confirmed))
	}
	if store.result != "" || store.failure != skills.ErrUnavailable.Error() || len(store.last.Uncertain) != 0 {
		t.Fatalf("unstarted reminder was reported as an effect: result=%q, failure=%q, uncertain=%v",
			store.result, store.failure, store.last.Uncertain)
	}
	if store.last.ToolInFlight != "" || len(store.last.Pending) != 0 || len(store.last.Effects) != 0 {
		t.Fatalf("unstarted reminder was left pending or credited: %+v", store.last)
	}
	receipts := 0
	for _, message := range store.last.Messages {
		if message.Role == "tool" && message.CallID() == "c1" {
			receipts++
			var receipt struct {
				Error string `json:"error"`
			}
			if err := json.Unmarshal([]byte(message.Text()), &receipt); err != nil ||
				!strings.Contains(receipt.Error, "blocked before dispatch") {
				t.Fatalf("reminder did not get a denial receipt: %s", message.Text())
			}
		}
	}
	if receipts != 1 {
		t.Fatalf("unstarted reminder has %d receipts, want one", receipts)
	}
}
