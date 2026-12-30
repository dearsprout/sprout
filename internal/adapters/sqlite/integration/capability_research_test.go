package integration_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	skillfiles "github.com/dearsprout/sprout/internal/adapters/exec/resources"
	sqlite "github.com/dearsprout/sprout/internal/adapters/sqlite"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	ideasstore "github.com/dearsprout/sprout/internal/adapters/sqlite/ideas"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	skills "github.com/dearsprout/sprout/internal/capabilities/skill"
	ideasdata "github.com/dearsprout/sprout/internal/features/ideas/contract"
	"github.com/dearsprout/sprout/internal/features/proactivity"
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	registry "github.com/dearsprout/sprout/internal/registry"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func researchDependencyFixture(t *testing.T, s *sqlite.Store, sid string) (*proactivitydata.CapabilityResearch, skills.Policy, string) {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, "private-guide")
	sqltest.Require(t, os.Mkdir(dir, 0700))
	path := filepath.Join(dir, "SKILL.md")
	sqltest.Require(t, os.WriteFile(path, []byte("---\nname: Private guide\ndescription: Specific research workflow\nrequires: [local_resources]\n---\nCompare the two local plans using their actual constraints."), 0600))
	loaded, err := registry.ManagedSkills(skillfiles.Reader{}, sqltest.BundledSkillsDir(t), root)
	sqltest.Require(t, err)
	var version string
	for _, item := range loaded {
		if item.ID == "private-guide" {
			version = item.Version
		}
	}
	if version == "" {
		t.Fatal("missing private fixture")
	}
	policy, err := s.SaveSkillPolicy(t.Context(), "private-guide", skills.Policy{Enabled: true, GrantVersion: version, Grants: []string{"local_resources"}}, 0)
	sqltest.Require(t, err)
	catalog := skills.NewCatalog(loaded, s)
	s.SetCapabilityResearchValidator(catalog.CheckResearchUsesWithPolicies)
	search, err := catalog.ResearchSearch(t.Context(), "private-guide")
	sqltest.Require(t, err)
	doc, err := catalog.ResearchRead(t.Context(), "private-guide")
	sqltest.Require(t, err)
	research := &proactivitydata.CapabilityResearch{Version: proactivitydata.CapabilityResearchVersion, SessionID: sid, Status: "complete", Queries: []string{"private-guide"}, Searches: []skills.ResearchSearch{search}, Connectors: []proactivitydata.CapabilityConnectorSearch{proactivity.SearchConnectorCapabilities(nil, "private-guide")}, Selected: []string{doc.ID}, Documents: []skills.ResearchDocument{doc}, Uses: []skills.ResearchUse{doc.Use}}
	if !research.Valid(sid) {
		t.Fatal("invalid evidence fixture")
	}
	return research, policy, path
}

func TestCapabilityResearchDurableAuthorizationAndReplay(t *testing.T) {
	s, ctx, w, packet := proactiveFixture(t)
	research, policy, _ := researchDependencyFixture(t, s, w.SessionID)
	packet.CapabilityResearch = research
	p := sqltest.PersonalizedFixture()
	p.EvidenceMessageIDs = []string{packet.Messages[0].ID}
	p = reviewedLegacyIdea(t, p)
	w = claimDaily(t, s, w)
	sqltest.Require(t, s.FinishIdeas(ctx, w, packet, proactivitydata.Proposal{Ideas: []ideasdata.Proposal{p}}, proactivitydata.Selection{IdeaKeys: []string{p.Key}, Reason: "A concrete comparison"}))
	id := ideasstore.PersonalizedIdeaID(w.SessionID, p.Key)
	input := ideasdata.ExecuteInput{SessionID: w.SessionID, RequestID: recorderr.NewID(), Mode: ideasdata.SelectedItems, ItemIDs: []string{"checklist"}}
	first, err := s.ExecuteIdea(ctx, id, input)
	sqltest.Require(t, err)
	// A published card's dependencies and verdict cannot be rewritten in place.
	for _, column := range []string{"capability_research", "authoring_review"} {
		if _, err = s.Pool.ExecContext(ctx, "UPDATE ideas SET "+column+"=NULL WHERE idea_id=?1", id); err == nil {
			t.Fatalf("mutable %s", column)
		}
	}
	policy.Enabled = false
	policy, err = s.SaveSkillPolicy(ctx, "private-guide", policy, policy.Revision)
	sqltest.Require(t, err)
	if _, err = s.IdeaDetail(ctx, id); !errors.Is(err, recorderr.ErrNotFound) {
		t.Fatalf("revoked card detail: %v", err)
	}
	list, err := s.IdeaCatalog(ctx)
	sqltest.Require(t, err)
	for _, item := range list {
		if item.ID == id {
			t.Fatal("revoked card exposed")
		}
	}
	retry := input
	retry.RequestID = recorderr.NewID()
	if _, err = s.ExecuteIdea(ctx, id, retry); !errors.Is(err, recorderr.ErrNotFound) {
		t.Fatalf("revoked new activation: %v", err)
	}
	replay, err := s.ExecuteIdea(ctx, id, input)
	sqltest.Require(t, err)
	if replay.ID != first.ID || replay.App.ID != first.App.ID {
		t.Fatal("revocation destroyed completed receipt")
	}
	policy.Enabled = true
	_, err = s.SaveSkillPolicy(ctx, "private-guide", policy, policy.Revision)
	sqltest.Require(t, err)
	if _, err = s.IdeaDetail(ctx, id); !errors.Is(err, recorderr.ErrNotFound) {
		t.Fatalf("ABA admitted old skill body: %v", err)
	}
}

func TestCapabilityResearchCommitAndDeliveryFailClosed(t *testing.T) {
	for _, cause := range []string{"revoke", "body", "scope", "session", "validator"} {
		t.Run(cause, func(t *testing.T) {
			s, ctx, w, packet := proactiveFixture(t)
			research, policy, path := researchDependencyFixture(t, s, w.SessionID)
			packet.CapabilityResearch = research
			switch cause {
			case "revoke":
				policy.Enabled = false
				_, err := s.SaveSkillPolicy(ctx, "private-guide", policy, policy.Revision)
				sqltest.Require(t, err)
			case "body":
				sqltest.Require(t, os.WriteFile(path, []byte("replacement instructions"), 0600))
			case "scope":
				research.Uses[0].Scope = "workspace:other"
			case "session":
				research.SessionID = recorderr.NewID()
			case "validator":
				s.SetCapabilityResearchValidator(nil)
			}
			p := reviewedLegacyIdea(t, sqltest.PersonalizedFixture())
			err := s.Write(ctx, func(tx *common.Tx) error {
				return ideasstore.ApplyProactiveIdeasWithConnectors(ctx, tx, w.SessionID, []ideasdata.Proposal{p}, time.Now(), packet)
			})
			if err == nil {
				t.Fatal("invalid dependency committed")
			}
			var n int
			sqltest.Require(t, s.Pool.QueryRowContext(ctx, "SELECT count(*) FROM ideas").Scan(&n))
			if n != 0 {
				t.Fatal("failed publish leaked card")
			}
		})
	}
	t.Run("pending_delivery", func(t *testing.T) {
		s, ctx, w, packet := proactiveFixture(t)
		research, policy, _ := researchDependencyFixture(t, s, w.SessionID)
		packet.CapabilityResearch = research
		p := proactiveOffer(packet)
		sqltest.Require(t, s.FinishProactivity(ctx, w, packet, p, proactivitydata.Selection{Keys: []string{p.Opportunities[0].Key}, Reason: "Synthetic useful result"}))
		policy.Enabled = false
		_, err := s.SaveSkillPolicy(ctx, "private-guide", policy, policy.Revision)
		sqltest.Require(t, err)
		calls := 0
		s.SetProactiveDeliveryReviewer(func(context.Context, proactivitydata.DeliveryPacket) (proactivitydata.DeliveryDecision, error) {
			calls++
			return proactivitydata.DeliveryDecision{Send: true, Text: "must not send"}, nil
		})
		sqltest.Require(t, s.DispatchProactiveDelivery(ctx, time.Now()))
		if calls != 0 {
			t.Fatal("revoked content reached delivery model")
		}
		messages, err := s.Messages(ctx, w.SessionID, 100)
		sqltest.Require(t, err)
		if len(messages) != 1 {
			t.Fatal("revoked content delivered")
		}
	})
}
