package skill

import resources "github.com/dearsprout/sprout/internal/adapters/exec/resources"

import recorderr "github.com/dearsprout/sprout/internal/shared/record"

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type researchPolicyFixture struct {
	values  map[string]Policy
	failure error
	reads   int
}

func (s *researchPolicyFixture) SkillPolicies(context.Context) (map[string]Policy, error) {
	s.reads++
	return s.values, s.failure
}
func (s *researchPolicyFixture) SkillPolicy(_ context.Context, id string) (Policy, error) {
	return storedPolicy(s.values, id), s.failure
}
func (s *researchPolicyFixture) SaveSkillPolicy(_ context.Context, id string, p Policy, rev int64) (Policy, error) {
	if storedPolicy(s.values, id).Revision != rev {
		return Policy{}, recorderr.ErrConflict
	}
	p.Revision = rev + 1
	s.values[id] = p
	return p, nil
}
func researchCatalogFixture(t *testing.T) (*Catalog, *researchPolicyFixture, string) {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, "private-guide")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{"SKILL.md": "---\nname: Private guide\ndescription: Specific research workflow\nrequires: [local_resources]\n---\nMAIN_ONLY_SENTINEL", "notes.md": "ATTACHMENT_MUST_NOT_BE_READ"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	items, err := fixturePackages(resources.Reader{}, "../../../extensions/skills", root)
	if err != nil {
		t.Fatal(err)
	}
	policy := &researchPolicyFixture{values: map[string]Policy{}}
	return NewCatalog(items, policy), policy, dir
}
func grantResearch(t *testing.T, c *Catalog, p *researchPolicyFixture) {
	t.Helper()
	s, err := c.find("private-guide")
	if err != nil {
		t.Fatal(err)
	}
	p.values[s.ID] = Policy{Enabled: true, Revision: 4, GrantVersion: s.Version, Grants: []string{localResources}}
}
func TestResearchSearchDistinguishesUnavailableAndExplicitHiddenSkill(t *testing.T) {
	c, p, _ := researchCatalogFixture(t)
	found, err := c.ResearchSearch(t.Context(), "private-guide")
	if err != nil || found.Status != "found" || len(found.Entries) != 1 || found.Entries[0].Status != "unavailable" || found.Entries[0].Reason != "missing_grants" {
		t.Fatalf("denied treated as absent: %+v %v", found, err)
	}
	absent, err := c.ResearchSearch(t.Context(), "uninstalled-name")
	if err != nil || absent.Status != "empty" {
		t.Fatal(absent, err)
	}
	grantResearch(t, c, p)
	for i := range c.items {
		if c.items[i].ID == "private-guide" {
			c.items[i].excludeFromPrompt = true
		}
	}
	inventory, err := c.ResearchInventory(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range inventory {
		if v.ID == "private-guide" {
			t.Fatal("hidden skill leaked in initial inventory")
		}
	}
	found, err = c.ResearchSearch(t.Context(), "private-guide")
	if err != nil || len(found.Entries) != 1 || found.Entries[0].Status != "available" {
		t.Fatal("explicit search lost hidden available skill", err)
	}
	for _, query := range []string{"", "x", " private-guide", "private\nname", strings.Repeat("x", 161)} {
		if _, err = c.ResearchSearch(t.Context(), query); !errors.Is(err, recorderr.ErrInvalid) {
			t.Fatalf("bad query accepted: %q", query)
		}
	}
	p.failure = errors.New("private database failure")
	if _, err = c.ResearchSearch(t.Context(), "private-guide"); !errors.Is(err, p.failure) {
		t.Fatal("catalog error became empty")
	}
}
func TestResearchMainOnlyPinsPolicyAndDiskContent(t *testing.T) {
	c, p, dir := researchCatalogFixture(t)
	grantResearch(t, c, p)
	// Removing the attachment after catalog creation proves this path never
	// reopens attachments while verifying the main instructions.
	if err := os.Remove(filepath.Join(dir, "notes.md")); err != nil {
		t.Fatal(err)
	}
	doc, err := c.ResearchRead(t.Context(), "private-guide")
	if err != nil {
		t.Fatal(err)
	}
	if doc.Body != "MAIN_ONLY_SENTINEL" || doc.Use.Scope != "instance" || doc.Use.Revision != 4 || len(doc.Use.BodyDigest) != 64 {
		t.Fatal("missing pinned document", doc)
	}
	if err = c.CheckResearchUses(t.Context(), []ResearchUse{doc.Use}); err != nil {
		t.Fatal(err)
	}
	before := p.reads
	if err = c.CheckResearchUsesWithPolicies(t.Context(), []ResearchUse{doc.Use}, p.values); err != nil || p.reads != before {
		t.Fatal("transaction snapshot queried policy store", err)
	}
	policy := p.values[doc.ID]
	policy.Enabled = false
	policy.Revision++
	p.values[doc.ID] = policy
	if err = c.CheckResearchUses(t.Context(), []ResearchUse{doc.Use}); !errors.Is(err, ErrUnavailable) {
		t.Fatal("revoked body remained usable", err)
	}
	policy.Enabled = true
	policy.Revision++
	p.values[doc.ID] = policy
	if err = c.CheckResearchUses(t.Context(), []ResearchUse{doc.Use}); !errors.Is(err, ErrUnavailable) {
		t.Fatal("policy ABA accepted old use", err)
	}
	doc, err = c.ResearchRead(t.Context(), "private-guide")
	if err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(filepath.Join(dir, "SKILL.md"))
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, "SKILL.md"), append(body, []byte("\nchanged")...), 0600); err != nil {
		t.Fatal(err)
	}
	if err = c.CheckResearchUses(t.Context(), []ResearchUse{doc.Use}); !errors.Is(err, ErrUnavailable) {
		t.Fatal("live file mutation was missed", err)
	}
	if _, err = c.ResearchRead(t.Context(), "private-guide"); !errors.Is(err, ErrUnavailable) {
		t.Fatal("loaded stale body returned after edit", err)
	}
}
func TestResearchDescriptorAndBodyBounds(t *testing.T) {
	c, p, dir := researchCatalogFixture(t)
	grantResearch(t, c, p)
	doc, err := c.ResearchRead(t.Context(), "private-guide")
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, "skill.yaml"), []byte("name: replacement\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = c.CheckResearchUses(t.Context(), []ResearchUse{doc.Use}); !errors.Is(err, ErrUnavailable) {
		t.Fatal("introduced descriptor accepted", err)
	}
	if err = os.Remove(filepath.Join(dir, "skill.yaml")); err != nil {
		t.Fatal(err)
	}
	doc.Use.Scope = "workspace:other"
	if err = c.CheckResearchUses(t.Context(), []ResearchUse{doc.Use}); !errors.Is(err, ErrUnavailable) {
		t.Fatal("wrong scope accepted")
	}
	for i := range c.items {
		if c.items[i].ID == "private-guide" {
			c.items[i].Body = strings.Repeat("x", ResearchBodyLimit+1)
		}
	}
	if _, err = c.ResearchRead(t.Context(), "private-guide"); !errors.Is(err, ErrUnavailable) {
		t.Fatal("oversize body entered research")
	}
}
