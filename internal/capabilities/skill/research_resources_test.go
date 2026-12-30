package skill

import resources "github.com/dearsprout/sprout/internal/adapters/exec/resources"

import recorderr "github.com/dearsprout/sprout/internal/shared/record"

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func resourceResearchFixture(t *testing.T, body string) (*Catalog, *researchPolicyFixture, string) {
	t.Helper()
	_, p, dir := researchCatalogFixture(t)
	for name, text := range map[string]string{
		"SKILL.md": "---\nname: Private guide\nrequires: [local_resources]\n---\nRead [the reference](notes.md), then `other.txt`. Never execute script.sh. https://example.invalid/hidden.md",
		"notes.md": body, "other.txt": "SECOND_REFERENCE", "hidden.md": "UNREFERENCED_PRIVATE", "script.sh": "exit 91",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	items, err := fixturePackages(resources.Reader{}, "../../../extensions/skills", filepath.Dir(dir))
	if err != nil {
		t.Fatal(err)
	}
	c := NewCatalog(items, p)
	grantResearch(t, c, p)
	return c, p, dir
}
func TestResearchResourceDirectedReadTruncationAndSnapshot(t *testing.T) {
	c, p, dir := resourceResearchFixture(t, strings.Repeat("界", 3000))
	doc, err := c.ResearchRead(t.Context(), "private-guide")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(doc.ResourcePaths, []string{"notes.md", "other.txt"}) {
		t.Fatal(doc.ResourcePaths)
	}
	// An unrelated deleted resource never invalidates an otherwise authorized read.
	if err = os.Remove(filepath.Join(dir, "hidden.md")); err != nil {
		t.Fatal(err)
	}
	resource, use, err := c.ResearchReadResource(t.Context(), doc.Use, "notes.md")
	if err != nil {
		t.Fatal(err)
	}
	if !resource.Valid() || !resource.Use.Truncated || resource.Use.Bytes != 9000 || len(resource.Body) != 8190 || len(doc.Use.Resources) != 0 {
		t.Fatal(resource.Use, len(resource.Body))
	}
	raw, _ := json.Marshal(use)
	var restored ResearchUse
	if err = json.Unmarshal(raw, &restored); err != nil || !restored.Equal(use) {
		t.Fatal(err)
	}
	before := p.reads
	if err = c.CheckResearchUsesWithPolicies(t.Context(), []ResearchUse{restored}, p.values); err != nil || before != p.reads {
		t.Fatal("snapshot policy read", err)
	}
	_, updated, err := c.ResearchReadResource(t.Context(), use, "other.txt")
	if err != nil || len(updated.Resources) != 2 || len(use.Resources) != 1 {
		t.Fatal("use mutation", err)
	}
	for _, name := range []string{"../notes.md", "/notes.md", "https://example.invalid/hidden.md", "hidden.md", "script.sh", "notes.md\x00", "notes.md"} {
		if _, _, err = c.ResearchReadResource(t.Context(), use, name); !errors.Is(err, recorderr.ErrInvalid) {
			t.Errorf("bad selection %q: %v", name, err)
		}
	}
}
func TestResearchResourceInvalidation(t *testing.T) {
	changes := map[string]func(*testing.T, *Catalog, *researchPolicyFixture, string){
		"changed": func(t *testing.T, c *Catalog, p *researchPolicyFixture, dir string) {
			os.WriteFile(filepath.Join(dir, "notes.md"), []byte("changed"), 0600)
		},
		"deleted": func(t *testing.T, c *Catalog, p *researchPolicyFixture, dir string) {
			os.Remove(filepath.Join(dir, "notes.md"))
		},
		"permissions": func(t *testing.T, c *Catalog, p *researchPolicyFixture, dir string) {
			os.Chmod(filepath.Join(dir, "notes.md"), 0400)
		},
		"main_changed": func(t *testing.T, c *Catalog, p *researchPolicyFixture, dir string) {
			os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("changed"), 0600)
		},
		"revoke": func(t *testing.T, c *Catalog, p *researchPolicyFixture, dir string) {
			v := p.values["private-guide"]
			v.Grants = nil
			v.Revision++
			p.values["private-guide"] = v
		},
		"disable": func(t *testing.T, c *Catalog, p *researchPolicyFixture, dir string) {
			v := p.values["private-guide"]
			v.Enabled = false
			v.Revision++
			p.values["private-guide"] = v
		},
		"policy_ABA": func(t *testing.T, c *Catalog, p *researchPolicyFixture, dir string) {
			v := p.values["private-guide"]
			v.Revision += 2
			p.values["private-guide"] = v
		},
		"escape": func(t *testing.T, c *Catalog, p *researchPolicyFixture, dir string) {
			outside := filepath.Join(t.TempDir(), "outside.md")
			os.WriteFile(outside, []byte("stable"), 0600)
			os.Remove(filepath.Join(dir, "notes.md"))
			os.Symlink(outside, filepath.Join(dir, "notes.md"))
		},
	}
	for name, change := range changes {
		t.Run(name, func(t *testing.T) {
			c, p, dir := resourceResearchFixture(t, "stable")
			doc, err := c.ResearchRead(t.Context(), "private-guide")
			if err != nil {
				t.Fatal(err)
			}
			_, use, err := c.ResearchReadResource(t.Context(), doc.Use, "notes.md")
			if err != nil {
				t.Fatal(err)
			}
			change(t, c, p, dir)
			if err = c.CheckResearchUsesWithPolicies(t.Context(), []ResearchUse{use}, p.values); !errors.Is(err, ErrUnavailable) {
				t.Fatal("stale resource accepted", err)
			}
			if _, _, err = c.ResearchReadResource(t.Context(), use, "other.txt"); !errors.Is(err, ErrUnavailable) {
				t.Fatal("stale evidence extended", err)
			}
		})
	}
}
func TestResearchResourcePrefixStillBindsUnreadTail(t *testing.T) {
	body := strings.Repeat("a", ResearchResourceLimit) + "tail"
	c, p, dir := resourceResearchFixture(t, body)
	doc, _ := c.ResearchRead(t.Context(), "private-guide")
	resource, use, err := c.ResearchReadResource(t.Context(), doc.Use, "notes.md")
	if err != nil {
		t.Fatal(err)
	}
	if !resource.Use.Truncated {
		t.Fatal("not truncated")
	}
	os.WriteFile(filepath.Join(dir, "notes.md"), []byte(strings.Repeat("a", ResearchResourceLimit)+"edit"), 0600)
	if err = c.CheckResearchUsesWithPolicies(t.Context(), []ResearchUse{use}, p.values); !errors.Is(err, ErrUnavailable) {
		t.Fatal("unread tail change ignored", err)
	}
}

func TestResearchResourceReferencesAreExactLocalNames(t *testing.T) {
	for _, body := range []string{"Read `notes.md`", "[notes](./notes.md)", "[notes](notes.md#part)", "notes.md"} {
		if !ResearchMentionsResource(body, "notes.md") {
			t.Errorf("lost local reference: %q", body)
		}
	}
	for _, body := range []string{"https://example.test/notes.md", "../notes.md", "/notes.md", "other-notes.md", "notes.md.bak", "folder/./notes.md"} {
		if ResearchMentionsResource(body, "notes.md") {
			t.Errorf("false local reference: %q", body)
		}
	}
}

func TestResearchResourceOldUseCannotAuthorizeReloadedVersion(t *testing.T) {
	c, p, dir := resourceResearchFixture(t, "stable")
	doc, err := c.ResearchRead(t.Context(), "private-guide")
	if err != nil {
		t.Fatal(err)
	}
	_, use, err := c.ResearchReadResource(t.Context(), doc.Use, "notes.md")
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, "notes.md"), []byte("new revision"), 0600); err != nil {
		t.Fatal(err)
	}
	items, err := fixturePackages(resources.Reader{}, "../../../extensions/skills", filepath.Dir(dir))
	if err != nil {
		t.Fatal(err)
	}
	current := NewCatalog(items, p)
	grantResearch(t, current, p)
	if err = current.CheckResearchUses(t.Context(), []ResearchUse{use}); !errors.Is(err, ErrUnavailable) {
		t.Fatal("old reference accepted under new version grant", err)
	}
}
