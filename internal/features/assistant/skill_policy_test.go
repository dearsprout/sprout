package assistant

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	resources "github.com/dearsprout/sprout/internal/adapters/exec/resources"
	inference "github.com/dearsprout/sprout/internal/adapters/model"
	skills "github.com/dearsprout/sprout/internal/capabilities/skill"
	skillcontext "github.com/dearsprout/sprout/internal/features/skills"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	registry "github.com/dearsprout/sprout/internal/registry"
	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

type fixtureSkillPolicy struct {
	policy skills.Policy
}

func (s *fixtureSkillPolicy) SkillPolicies(context.Context) (map[string]skills.Policy, error) {
	return map[string]skills.Policy{"private-guide": s.policy}, nil
}

func (s *fixtureSkillPolicy) SkillPolicy(context.Context, string) (skills.Policy, error) {
	return s.policy, nil
}

func (s *fixtureSkillPolicy) SaveSkillPolicy(_ context.Context, _ string, p skills.Policy, revision int64) (skills.Policy, error) {
	if revision != s.policy.Revision {
		return skills.Policy{}, recorderr.ErrConflict
	}
	p.Revision = revision + 1
	s.policy = p
	return p, nil
}

type skillWorkStore struct {
	*workStore
	afterRead func()
}

func (s *skillWorkStore) recordTrace(ctx context.Context, work workdata.Work, body runFixture) error {
	if err := s.workStore.recordTrace(ctx, work, body); err != nil {
		return err
	}
	if s.afterRead != nil && s.last.SkillUses["private-guide"] != "" {
		s.afterRead()
		s.afterRead = nil
	}
	return nil
}

func skillFixture(t *testing.T) (*skills.Catalog, string) {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, "private-guide")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{
		"SKILL.md": "---\nname: Private guide\nrequires: [local_resources]\n---\nPrivate instruction sentinel",
		"notes.md": "Private attachment sentinel",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	items, err := registry.ManagedSkills(resources.Reader{}, testBundledSkillsDir(t), root)
	if err != nil {
		t.Fatal(err)
	}
	return skills.NewCatalog(items, &fixtureSkillPolicy{policy: skills.Policy{Enabled: true}}), filepath.Join(dir, "notes.md")
}

func TestSkillRevocationStopsNextModelRound(t *testing.T) {
	catalogue, attachment := skillFixture(t)
	store := &skillWorkStore{workStore: &workStore{}}
	var requests atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		count := requests.Add(1)
		if count == 1 {
			replyLoadNamespaces(w, "skill")
			return
		}
		if count > 2 {
			t.Error("model was called after skill access was revoked")
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"choices":[{"finish_reason":"tool_calls","message":{"role":"assistant","tool_calls":[{"id":"read-1","type":"function","function":{"name":"skill.read","arguments":"{\"id\":\"private-guide\",\"path\":\"notes.md\"}"}}]}}]}`)
	}))
	defer provider.Close()
	run := newTestRuntime(store, inference.Config{Endpoint: provider.URL, Model: "fixture"}, catalogue, nil, nil, nil)
	work := workdata.Work{Submission: workdata.Submission{ID: "w", SessionID: "s", Kind: "chat", Text: "use the guide"}}
	read := rttool.Call{ToolCall: llm.ToolCall{Arguments: `{"id":"private-guide","path":"notes.md"}`, Name: "skill.read"}}
	if result := invoke(run.tools, t.Context(), work, read); strings.Contains(result, "sentinel") || !strings.Contains(result, "permission") {
		t.Fatalf("ungranted attachment result = %s", result)
	}
	views, err := catalogue.List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, view := range views {
		if view.ID != "private-guide" {
			continue
		}
		granted, err := catalogue.Update(t.Context(), view.ID, skills.Change{
			Revision: view.Revision, Version: view.Version, Capability: "local_resources", Granted: true,
		})
		if err != nil || !granted.Available {
			t.Fatalf("authorize skill: %+v, %v", granted, err)
		}
		store.afterRead = func() {
			if _, err := catalogue.Update(t.Context(), view.ID, skills.Change{
				Revision: granted.Revision, Version: view.Version, Capability: "local_resources",
			}); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := os.WriteFile(attachment, []byte("changed private attachment"), 0o600); err != nil {
		t.Fatal(err)
	}
	if result := invoke(run.tools, t.Context(), work, read); !strings.Contains(result, "not found") {
		t.Fatalf("a modified attachment retained its old grant: %s", result)
	}
	if err := os.WriteFile(attachment, []byte("Private attachment sentinel"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := run.execute(t.Context(), work); err != nil {
		t.Fatal(err)
	}
	if requests.Load() != 2 || !strings.Contains(store.failure, "missing permission") ||
		store.last.SkillUses["private-guide"] == "" ||
		!strings.Contains(store.last.Messages[len(store.last.Messages)-1].Text(), "Private attachment sentinel") {
		t.Fatalf("requests=%d failure=%q skillUses=%v", requests.Load(), store.failure, store.last.SkillUses)
	}

	checkpoint := store.last
	checkpoint.Final = "stale protected result"
	work.Failures = maxWorkFailures
	work.Resume, err = fixtureValue(checkpoint)
	if err != nil {
		t.Fatal(err)
	}
	if err := run.execute(t.Context(), work); err != nil {
		t.Fatal(err)
	}
	if store.result != "" || !strings.Contains(store.failure, "missing permission") {
		t.Fatalf("stale checkpoint completed: %q, %q", store.result, store.failure)
	}
}

func TestCheckpointRejectsMissingSkillDependency(t *testing.T) {
	call := rttool.Call{ToolCall: llm.ToolCall{Arguments: `{"id":"private-guide","path":"notes.md"}`, ID: "read", Name: "skill.read"}}
	input, err := json.Marshal(runFixture{
		Version: 1, System: "personal assistant", Final: "old text",
		Messages: []runagent.Item{
			runagent.Assistant("", []rttool.Call{call}...),
			runagent.ToolResult(call.ID, 0, "", `{"path":"notes.md","body":"previous content"}`),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	v := fixtureResume(input)
	if err := (&skills.Catalog{}).CheckUses(t.Context(), skillcontext.SkillUses(v.Items)); err == nil {
		t.Fatal("checkpoint with no skill dependency was accepted")
	}
}
