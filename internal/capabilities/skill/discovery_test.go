package skill

import resources "github.com/dearsprout/sprout/internal/adapters/exec/resources"

import recorderr "github.com/dearsprout/sprout/internal/shared/record"

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type discoveryPolicies map[string]Policy

func (p discoveryPolicies) SkillPolicies(context.Context) (map[string]Policy, error) { return p, nil }
func (p discoveryPolicies) SkillPolicy(_ context.Context, id string) (Policy, error) {
	return storedPolicy(p, id), nil
}
func (p discoveryPolicies) SaveSkillPolicy(_ context.Context, id string, v Policy, r int64) (Policy, error) {
	if storedPolicy(p, id).Revision != r {
		return Policy{}, recorderr.ErrConflict
	}
	v.Revision = r + 1
	p[id] = v
	return v, nil
}

func writePackage(t *testing.T, root, dir, body, descriptor string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(root, dir), 0700); err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{"SKILL.md": body, "skill.yaml": descriptor} {
		if name == "skill.yaml" && text == "" {
			continue
		}
		if err := os.WriteFile(filepath.Join(root, dir, name), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
}

func discovery(t *testing.T, root string, p discoveryPolicies) *Catalog {
	t.Helper()
	items, err := fixturePackages(resources.Reader{}, "../../../extensions/skills", root)
	if err != nil {
		t.Fatal(err)
	}
	return NewCatalog(items, p)
}

func TestDescriptorDiscoveryAndPromptVisibility(t *testing.T) {
	root := t.TempDir()
	ctx := t.Context()
	descriptor := "name: by_name\ntitle: Display title\ninclude_in_prompt: false\nrequires: [local_resources]\n"
	writePackage(t, root, "by-directory", "Read guidance", descriptor)
	if err := os.WriteFile(filepath.Join(root, "by-directory", "notes.txt"), []byte("attachment"), 0600); err != nil {
		t.Fatal(err)
	}
	p := discoveryPolicies{}
	c := discovery(t, root, p)
	s, err := c.find("by_name")
	if err != nil {
		t.Fatal(err)
	}
	if s.Name != "Display title" || s.dirName != "by-directory" {
		t.Fatalf("wrong identity: %+v", s)
	}
	if _, err = c.Update(ctx, s.ID, Change{Version: s.Version, Capability: localResources, Granted: true}); err != nil {
		t.Fatal(err)
	}
	opened, err := c.Open(ctx, s.ID)
	if err != nil {
		t.Fatal(err)
	}
	if body, err := opened.ReadResource("notes.txt"); err != nil || body != "attachment" {
		t.Fatalf("resource=%q,%v", body, err)
	}
	found, err := c.Search(ctx, "by_name")
	if err != nil || len(found) != 1 {
		t.Fatalf("search: %v %v", found, err)
	}
	prompt, err := c.ForModel(ctx, map[string]string{s.ID: s.Version})
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range prompt {
		if item.ID == s.ID {
			t.Fatal("hidden skill entered prompt")
		}
	}
	writePackage(t, root, "by-directory", "Read guidance", strings.ReplaceAll(descriptor, "false", "true"))
	changed := discovery(t, root, p)
	if err := changed.CheckUses(ctx, map[string]string{s.ID: s.Version}); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("old checkpoint: %v", err)
	}
	if _, err := changed.Open(ctx, s.ID); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("old grant: %v", err)
	}
}

func TestAmendmentBindsBaseNameBodyAndPolicy(t *testing.T) {
	root := t.TempDir()
	ctx := t.Context()
	baseBody := "Original guidance.\n"
	baseDescriptor := "name: exact_base\n"
	digest := sha256.Sum256([]byte(baseBody))
	writePackage(t, root, "base-folder", baseBody, baseDescriptor)
	writePackage(t, root, "patch-folder", "Local amendment.\n", "name: local_patch\namends:\n  skill: exact_base\n  reviewed_revision: "+hex.EncodeToString(digest[:])+"\n")
	policies := discoveryPolicies{}
	c := discovery(t, root, policies)
	patch, err := c.Open(ctx, "local_patch")
	if err != nil || patch.Amends != "exact_base" || patch.Body != "Local amendment." {
		t.Fatalf("amendment = %+v, %v", patch, err)
	}
	results, err := c.Search(ctx, "exact_base")
	if err != nil || len(results) != 2 {
		t.Fatalf("related skills = %v, %v", results, err)
	}
	used := map[string]string{patch.ID: patch.Version}
	policies["exact_base"] = Policy{Enabled: false, Revision: 1}
	if err := c.CheckUses(ctx, used); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("disabled base was accepted: %v", err)
	}
	policies["exact_base"] = Policy{Enabled: true, Revision: 2}
	writePackage(t, root, "base-folder", baseBody+"Changed.\n", baseDescriptor)
	for _, catalog := range []*Catalog{c, discovery(t, root, policies)} {
		if _, err := catalog.Open(ctx, "local_patch"); !errors.Is(err, ErrUnavailable) {
			t.Fatalf("changed base was accepted: %v", err)
		}
	}
}

func TestInvalidPackagesRemainVisibleWithoutBreakingSiblings(t *testing.T) {
	root := t.TempDir()
	ctx := t.Context()
	writePackage(t, root, "good", "usable", "")
	writePackage(t, root, "broken", "---\nname: [\n---\n", "")
	writePackage(t, root, "unsupported", "---\nrequires: [network_magic]\n---\nbody", "")
	writePackage(t, root, "host", "body", "name: original_host\navailability:\n  confidential_vm: false\n")
	writePackage(t, root, "unknown", "body", "name: unknown\nnew_capability: true\n")
	writePackage(t, root, "amend", "body", "name: amend\namends: another\n")
	p := discoveryPolicies{"broken": {Enabled: false, Revision: 7, GrantVersion: "old", Grants: []string{localResources}}}
	c := discovery(t, root, p)
	views, err := c.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for id, reason := range map[string]string{"broken": "load_failed", "unsupported": "unsupported_requirement", "original_host": "host_unverified", "unknown": "unsupported_descriptor", "amend": "unsupported_amends"} {
		s, err := c.find(id)
		if err != nil {
			t.Fatal(err)
		}
		v := s.view(storedPolicy(p, id))
		if v.Reason != reason || v.Available || v.Editable || v.Version == "" {
			t.Fatalf("invalid view: %+v", v)
		}
		if _, err := c.Open(ctx, id); !errors.Is(err, ErrUnavailable) {
			t.Fatalf("open invalid %s: %v", id, err)
		}
		enabled := true
		if _, err := c.Update(ctx, id, Change{Enabled: &enabled, Revision: 7}); !errors.Is(err, recorderr.ErrConflict) {
			t.Fatalf("edit invalid %s: %v", id, err)
		}
	}
	if _, err := c.Open(ctx, "good"); err != nil {
		t.Fatal(err)
	}
	if p["broken"].Revision != 7 || p["broken"].GrantVersion != "old" {
		t.Fatal("discovery overwrote policy")
	}
	encoded, _ := json.Marshal(views)
	if strings.Contains(string(encoded), root) {
		t.Fatal("host path in API")
	}
}

func TestSameManifestNameConflictsAndRecovers(t *testing.T) {
	root := t.TempDir()
	ctx := t.Context()
	writePackage(t, root, "first", "body", "name: same\n")
	p := discoveryPolicies{}
	original := discovery(t, root, p)
	s, _ := original.find("same")
	writePackage(t, root, "second", "body", "name: same\n")
	c := discovery(t, root, p)
	conflict, _ := c.find("same")
	if conflict.problem != "source_conflict" || len(conflict.sources) != 2 {
		t.Fatalf("conflict=%+v", conflict)
	}
	if err := c.CheckUses(ctx, map[string]string{"same": s.Version}); !errors.Is(err, ErrUnavailable) {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(root, "second")); err != nil {
		t.Fatal(err)
	}
	recovered := discovery(t, root, p)
	if err := recovered.CheckUses(ctx, map[string]string{"same": s.Version}); err != nil {
		t.Fatal(err)
	}
}

func TestUnsupportedManifestStillConflictsByDeclaredName(t *testing.T) {
	root := t.TempDir()
	writePackage(t, root, "first", "body", "name: same\n")
	writePackage(t, root, "second", "body", "name: same\nfuture_capability: true\n")
	c := discovery(t, root, discoveryPolicies{})
	s, err := c.find("same")
	if err != nil || s.problem != "source_conflict" || len(s.sources) != 2 {
		t.Fatalf("invalid candidate bypassed conflict: %+v, %v", s, err)
	}
	if _, err := c.Open(t.Context(), "same"); !errors.Is(err, ErrUnavailable) {
		t.Fatal(err)
	}
}

func TestLegacyContentRevisionIsUnchanged(t *testing.T) {
	root := t.TempDir()
	body := "---\nname: Legacy title\n---\nlegacy body"
	writePackage(t, root, "legacy", body, "")
	s, err := discovery(t, root, discoveryPolicies{}).find("legacy")
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256([]byte(root + "\x00" + body))
	if s.Version != hex.EncodeToString(digest[:]) || s.Name != "Legacy title" {
		t.Fatalf("legacy identity changed: %+v", s)
	}
}
