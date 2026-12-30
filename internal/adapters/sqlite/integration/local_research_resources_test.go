package integration_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	skillfiles "github.com/dearsprout/sprout/internal/adapters/exec/resources"
	sqlite "github.com/dearsprout/sprout/internal/adapters/sqlite"
	ideasstore "github.com/dearsprout/sprout/internal/adapters/sqlite/ideas"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	skills "github.com/dearsprout/sprout/internal/capabilities/skill"
	ideasdata "github.com/dearsprout/sprout/internal/features/ideas/contract"
	"github.com/dearsprout/sprout/internal/features/proactivity"
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	registry "github.com/dearsprout/sprout/internal/registry"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func localResourceDependency(t *testing.T, s *sqlite.Store, sid string) (*proactivitydata.CapabilityResearch, string) {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, "resource-guide")
	sqltest.Require(t, os.Mkdir(dir, 0700))
	sqltest.Require(t, os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("---\nname: Resource guide\ndescription: Local comparison instructions\nrequires: [local_resources]\n---\nRead [reference](reference.md) to compare these plans."), 0600))
	path := filepath.Join(dir, "reference.md")
	sqltest.Require(t, os.WriteFile(path, []byte(strings.Repeat("x", 9000)+" original tail"), 0600))
	loaded, err := registry.ManagedSkills(skillfiles.Reader{}, sqltest.BundledSkillsDir(t), root)
	sqltest.Require(t, err)
	var version string
	for _, skill := range loaded {
		if skill.ID == "resource-guide" {
			version = skill.Version
		}
	}
	if version == "" {
		t.Fatal("fixture not loaded")
	}
	_, err = s.SaveSkillPolicy(t.Context(), "resource-guide", skills.Policy{Enabled: true, GrantVersion: version, Grants: []string{"local_resources"}}, 0)
	sqltest.Require(t, err)
	catalog := skills.NewCatalog(loaded, s)
	s.SetCapabilityResearchValidator(catalog.CheckResearchUsesWithPolicies)
	search, err := catalog.ResearchSearch(t.Context(), "resource-guide")
	sqltest.Require(t, err)
	doc, err := catalog.ResearchRead(t.Context(), "resource-guide")
	sqltest.Require(t, err)
	resource, use, err := catalog.ResearchReadResource(t.Context(), doc.Use, "reference.md")
	sqltest.Require(t, err)
	doc.Use = use
	doc.Resources = []skills.ResearchResourceDocument{resource}
	research := &proactivitydata.CapabilityResearch{Version: proactivitydata.CapabilityResearchVersion, SessionID: sid, Status: "complete", Queries: []string{"resource-guide"}, Searches: []skills.ResearchSearch{search}, Connectors: []proactivitydata.CapabilityConnectorSearch{proactivity.SearchConnectorCapabilities(nil, "resource-guide")}, Selected: []string{doc.ID}, Documents: []skills.ResearchDocument{doc}, Uses: []skills.ResearchUse{use}, ResourceSelected: []proactivitydata.CapabilityResourceSelection{{SkillID: doc.ID, Path: "reference.md"}}}
	if !research.Valid(sid) {
		t.Fatal("invalid resource binding")
	}
	return research, path
}

func TestLocalResearchResourceDependenciesAtCommitActivationAndDelivery(t *testing.T) {
	for _, boundary := range []string{"commit", "activation", "delivery"} {
		for _, change := range []string{"tail", "deleted", "symlink"} {
			t.Run(boundary+"/"+change, func(t *testing.T) {
				s, ctx, w, p := proactiveFixture(t)
				w = claimDaily(t, s, w)
				research, path := localResourceDependency(t, s, w.SessionID)
				p.CapabilityResearch = research
				proposal := proactiveOffer(p)
				idea := sqltest.PersonalizedFixture()
				idea.EvidenceMessageIDs = []string{p.Messages[0].ID}
				idea = reviewedLegacyIdea(t, idea)
				proposal.Ideas = []ideasdata.Proposal{idea}
				selection := proactivitydata.Selection{Keys: []string{proposal.Opportunities[0].Key}, IdeaKeys: []string{idea.Key}, Reason: "local instructions read"}
				if boundary != "commit" {
					sqltest.Require(t, s.FinishIdeas(ctx, w, p, proposal, selection))
				}
				switch change {
				case "tail":
					sqltest.Require(t, os.WriteFile(path, []byte(strings.Repeat("x", 9000)+" modified tail"), 0600))
				case "deleted":
					sqltest.Require(t, os.Remove(path))
				case "symlink":
					sqltest.Require(t, os.Remove(path))
					target := filepath.Join(t.TempDir(), "outside.md")
					sqltest.Require(t, os.WriteFile(target, []byte(strings.Repeat("x", 9000)+" original tail"), 0600))
					sqltest.Require(t, os.Symlink(target, path))
				}
				switch boundary {
				case "commit":
					if err := s.FinishIdeas(ctx, w, p, proposal, selection); err == nil {
						t.Fatal("changed local resource committed")
					}
				case "activation":
					id := ideasstore.PersonalizedIdeaID(w.SessionID, idea.Key)
					if _, err := s.ExecuteIdea(ctx, id, ideasdata.ExecuteInput{SessionID: w.SessionID, RequestID: recorderr.NewID(), Mode: ideasdata.Full}); !errors.Is(err, recorderr.ErrNotFound) {
						t.Fatal("changed resource activation", err)
					}
				case "delivery":
					calls := 0
					s.SetProactiveDeliveryReviewer(func(context.Context, proactivitydata.DeliveryPacket) (proactivitydata.DeliveryDecision, error) {
						calls++
						return proactivitydata.DeliveryDecision{Send: true, Text: "must not send"}, nil
					})
					sqltest.Require(t, s.DispatchProactiveDelivery(ctx, time.Now()))
					if calls != 0 {
						t.Fatal("stale resource reached model")
					}
					var status string
					sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT status FROM proactivity_opportunities`).Scan(&status))
					if status != "stale" {
						t.Fatal(status)
					}
				}
			})
		}
	}
}
