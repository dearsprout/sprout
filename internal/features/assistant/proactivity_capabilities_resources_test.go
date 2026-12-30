package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dearsprout/sprout/internal/adapters/exec/resources"
	skills "github.com/dearsprout/sprout/internal/capabilities/skill"
	"github.com/dearsprout/sprout/internal/features/proactivity"
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	"github.com/dearsprout/sprout/internal/features/proactivity/observer"
	"github.com/dearsprout/sprout/internal/registry"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func capabilityResourceFixture(t *testing.T) (*skills.Catalog, string) {
	t.Helper()
	_, path := skillFixture(t)
	dir := filepath.Dir(path)
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("---\nname: Private guide\nrequires: [local_resources]\n---\nRead `notes.md` and [second](second.txt)."), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "second.txt"), []byte("SECOND_RESOURCE"), 0600); err != nil {
		t.Fatal(err)
	}
	items, err := registry.ManagedSkills(resources.Reader{}, testBundledSkillsDir(t), filepath.Dir(dir))
	if err != nil {
		t.Fatal(err)
	}
	c := skills.NewCatalog(items, &fixtureSkillPolicy{policy: skills.Policy{Enabled: true}})
	grantDispatchSkill(t, c)
	return c, path
}
func TestCapabilityResourceSelectionAndEveryReadResume(t *testing.T) {
	for _, stopAt := range []int{0, 1, 2} {
		t.Run(string(rune('0'+stopAt)), func(t *testing.T) {
			c, _ := capabilityResourceFixture(t)
			calls := 0
			r := readerContextRuntime(t, func(system, body string) string {
				calls++
				switch system {
				case observer.ProactiveCapabilityQueryPrompt(context.Background()):
					return `{"queries":["private-guide"]}`
				case observer.ProactiveCapabilityReadPrompt(context.Background()):
					return `{"skillIds":["private-guide"]}`
				case observer.ProactiveCapabilityResourcePrompt(context.Background()):
					if !strings.Contains(body, "resourcePaths") || !strings.Contains(body, "notes.md") || strings.Contains(body, "Private attachment sentinel") {
						t.Error("resource selection must have paths and main instructions only")
					}
					return `{"resources":[{"skillId":"private-guide","path":"notes.md"},{"skillId":"private-guide","path":"second.txt"}]}`
				default:
					t.Error("unexpected stage")
					return `{}`
				}
			})
			r.skills = c
			r.store = &proactivePipelineStore{}
			work, packet := capabilityWork()
			var research *proactivitydata.CapabilityResearch
			var durable []byte
			save := func() error {
				raw, err := json.Marshal(research)
				if err != nil {
					return err
				}
				durable = raw
				count := 0
				for _, doc := range research.Documents {
					count += len(doc.Resources)
				}
				if research.Status == "resources_selected" && count == stopAt {
					return context.Canceled
				}
				return nil
			}
			if err := r.Observer().PrepareProactiveCapabilities(t.Context(), work, packet, &research, save); !errors.Is(err, context.Canceled) {
				t.Fatal("checkpoint interruption", err)
			}
			var resumed *proactivitydata.CapabilityResearch
			if err := json.Unmarshal(durable, &resumed); err != nil {
				t.Fatal(err)
			}
			if !resumed.Valid(work.SessionID) {
				t.Fatal("invalid persisted intermediate state")
			}
			if err := r.Observer().PrepareProactiveCapabilities(t.Context(), work, packet, &resumed, func() error { return nil }); err != nil {
				t.Fatal(err)
			}
			if calls != 3 || resumed.Status != "complete" || len(resumed.Documents[0].Resources) != 2 || len(resumed.Uses[0].Resources) != 2 {
				t.Fatal("selection reissued or resources missing", calls, resumed)
			}
			resumed.Documents[0].Resources[0].Body = "tampered"
			if err := r.Observer().ValidateProactiveCapabilities(t.Context(), work.SessionID, resumed); !errors.Is(err, recorderr.ErrConflict) {
				t.Fatal("tampered resource admitted", err)
			}
		})
	}
}
func TestCapabilityResourceResumeRejectsChangedAlreadyReadFile(t *testing.T) {
	c, path := capabilityResourceFixture(t)
	calls := 0
	r := readerContextRuntime(t, func(system, body string) string {
		calls++
		switch system {
		case observer.ProactiveCapabilityQueryPrompt(context.Background()):
			return `{"queries":["private-guide"]}`
		case observer.ProactiveCapabilityReadPrompt(context.Background()):
			return `{"skillIds":["private-guide"]}`
		default:
			return `{"resources":[{"skillId":"private-guide","path":"notes.md"},{"skillId":"private-guide","path":"second.txt"}]}`
		}
	})
	r.skills = c
	r.store = &proactivePipelineStore{}
	work, packet := capabilityWork()
	var research *proactivitydata.CapabilityResearch
	save := func() error {
		if len(research.Documents) > 0 && len(research.Documents[0].Resources) == 1 {
			return context.Canceled
		}
		return nil
	}
	if err := r.Observer().PrepareProactiveCapabilities(t.Context(), work, packet, &research, save); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := r.Observer().PrepareProactiveCapabilities(t.Context(), work, packet, &research, func() error { return nil }); !errors.Is(err, skills.ErrUnavailable) {
		t.Fatal("deleted source reached next step", err)
	}
	if calls != 3 || len(research.Documents[0].Resources) != 1 {
		t.Fatal("ran work after deletion")
	}
}
func TestCapabilityResourceChooserCannotInventPathOrBroadenRead(t *testing.T) {
	for _, response := range []string{
		`{"resources":[{"skillId":"private-guide","path":"../outside.md"}]}`,
		`{"resources":[{"skillId":"other","path":"notes.md"}]}`,
		`{"resources":[{"skillId":"private-guide","path":"notes.md"},{"skillId":"private-guide","path":"notes.md"}]}`,
		`{"resources":[{},{},{},{}]}`,
	} {
		t.Run(response, func(t *testing.T) {
			c, _ := capabilityResourceFixture(t)
			r := readerContextRuntime(t, func(system, body string) string {
				switch system {
				case observer.ProactiveCapabilityQueryPrompt(context.Background()):
					return `{"queries":["private-guide"]}`
				case observer.ProactiveCapabilityReadPrompt(context.Background()):
					return `{"skillIds":["private-guide"]}`
				default:
					return response
				}
			})
			r.skills = c
			r.store = &proactivePipelineStore{}
			work, packet := capabilityWork()
			var research *proactivitydata.CapabilityResearch
			if err := r.Observer().PrepareProactiveCapabilities(t.Context(), work, packet, &research, func() error { return nil }); !errors.Is(err, recorderr.ErrInvalid) {
				t.Fatal("invalid resource selection", err)
			}
			if len(research.Documents[0].Resources) != 0 {
				t.Fatal("read occurred before validation")
			}
		})
	}
}
func TestCapabilityHistoricalCheckpointRejectedWithoutResourceResearch(t *testing.T) {
	c, _ := capabilityResourceFixture(t)
	r := readerContextRuntime(t, func(string, string) string { t.Fatal("legacy checkpoint requested new model selection"); return "" })
	r.skills = c
	r.store = &proactivePipelineStore{}
	work, packet := capabilityWork()
	doc, err := c.ResearchRead(t.Context(), "private-guide")
	if err != nil {
		t.Fatal(err)
	}
	search, err := c.ResearchSearch(t.Context(), "private-guide")
	if err != nil {
		t.Fatal(err)
	}
	research := &proactivitydata.CapabilityResearch{Version: 1, SessionID: work.SessionID, Status: "selected", Queries: []string{"private-guide"}, Searches: []skills.ResearchSearch{search}, Connectors: []proactivitydata.CapabilityConnectorSearch{proactivity.SearchConnectorCapabilities(nil, "private-guide")}, Selected: []string{"private-guide"}, Documents: []skills.ResearchDocument{doc}, Uses: []skills.ResearchUse{doc.Use}}
	if err = r.Observer().PrepareProactiveCapabilities(t.Context(), work, packet, &research, func() error { t.Fatal("old checkpoint saved"); return nil }); !errors.Is(err, recorderr.ErrConflict) {
		t.Fatal("old capability checkpoint accepted", err)
	}
	if research.Status != "selected" || research.Version != 1 || len(research.ResourceSelected) != 0 || len(research.Documents[0].Resources) != 0 {
		t.Fatal("legacy semantics changed")
	}
}
