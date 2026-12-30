package skill

import resources "github.com/dearsprout/sprout/internal/adapters/exec/resources"

import (
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestLoadsAndBlocksConflictingSkills(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "sprout-planning")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("---\nname: Custom plan\ndescription: >\n  Plan in\n  two stages\n---\n\nUse plans."), 0o600); err != nil {
		t.Fatal(err)
	}
	items, err := fixturePackages(resources.Reader{}, "../../../extensions/skills", root)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range items {
		if item.ID == "sprout-planning" {
			if item.problem != "source_conflict" || item.Body != "" || len(item.sources) != 2 || item.permits(Policy{Enabled: true}) {
				t.Fatalf("conflict = %+v", item)
			}
			return
		}
	}
	t.Fatal("loaded skill not present")
}

func TestSkillResourcesStayWithinSkillRoot(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "example")
	if err := os.MkdirAll(filepath.Join(dir, "references"), 0o700); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{"example/SKILL.md": "guidance", "example/references/steps.md": "Do step one.", "other.md": "outside"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(filepath.Join(root, "other.md"), filepath.Join(dir, "escape.md")); err != nil {
		t.Fatal(err)
	}
	items, err := fixturePackages(resources.Reader{}, "../../../extensions/skills", root)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range items {
		if item.ID != "example" {
			continue
		}
		paths, err := item.ResourcePaths()
		if err != nil || len(paths) != 1 || paths[0] != "references/steps.md" {
			t.Fatalf("resource paths = %v, %v", paths, err)
		}
		if body, err := item.ReadResource(paths[0]); err != nil || body != "Do step one." {
			t.Fatalf("resource body = %q, %v", body, err)
		}
		for _, invalid := range []string{"../other.md", "escape.md", "/etc/passwd", "SKILL.md"} {
			if _, err := item.ReadResource(invalid); err == nil {
				t.Errorf("resource path %q should have been rejected", invalid)
			}
		}
		return
	}
	t.Fatal("example skill not loaded")
}

func TestBuiltinDynamicAppTemplatesAreVersionedTextResources(t *testing.T) {
	find := func(root string) Skill {
		t.Helper()
		items, err := fixturePackages(resources.Reader{}, "../../../extensions/skills", root)
		if err != nil {
			t.Fatal(err)
		}
		i := slices.IndexFunc(items, func(skill Skill) bool { return skill.ID == "sprout-app-building" })
		if i < 0 {
			t.Fatal("sprout-app-building skill missing")
		}
		return items[i]
	}
	skill := find("")
	paths, err := skill.ResourcePaths()
	if err != nil {
		t.Fatal(err)
	}
	for name, marker := range map[string]string{
		"templates/progress/index.html": "进度清单",
		"templates/progress/server.js":  "list_items",
	} {
		body, err := skill.ReadResource(name)
		if err != nil || !strings.Contains(body, marker) || !slices.Contains(paths, name) {
			t.Fatalf("embedded template %s: %v", name, err)
		}
		if _, pinned := skill.resourceVersions[name]; !pinned {
			t.Fatalf("template %s is outside the skill version", name)
		}
	}
	root := t.TempDir()
	folder := filepath.Join(root, "sprout-app-building")
	name := "templates/example.js"
	if err := os.MkdirAll(filepath.Join(folder, "templates"), 0o700); err != nil {
		t.Fatal(err)
	}
	for path, content := range map[string]string{"SKILL.md": "local replacement", name: "text"} {
		if err := os.WriteFile(filepath.Join(folder, path), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	local := find(root)
	paths, err = local.ResourcePaths()
	if err != fs.ErrInvalid || len(paths) != 0 {
		t.Fatalf("conflicting template paths = %v, %v", paths, err)
	}
	if _, err := local.ReadResource(name); err != fs.ErrInvalid {
		t.Fatalf("local overridden template read = %v", err)
	}
}

func TestChatWidgetTemplatesArePinnedAndBuiltinOnly(t *testing.T) {
	const dir = "../../../extensions/skills"
	items, err := fixturePackages(resources.Reader{}, dir, "")
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(items, func(s Skill) bool { return s.ID == "sprout-widget-design" })
	if i < 0 {
		t.Fatal("missing sprout-widget-design skill")
	}
	s := items[i]
	for _, name := range []string{"references/catalog.json", "references/parts.md", "templates/storage.html"} {
		if _, pinned := s.resourceVersions[name]; !pinned {
			t.Fatalf("unversioned %s", name)
		}
	}
	if s.validResource("templates/example.js") || s.validResource("references/example.html") {
		t.Fatal("unexpected card resource type")
	}
	s.builtin = false
	if s.validResource("templates/storage.html") {
		t.Fatal("local skill gained access to HTML resources")
	}
}

func TestSproutOpsSkillLoadsWithReferences(t *testing.T) {
	const dir = "../../../extensions/skills"
	items, err := fixturePackages(resources.Reader{}, dir, "")
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(items, func(s Skill) bool { return s.ID == "sprout-operations" })
	if i < 0 {
		t.Fatal("missing sprout-operations skill")
	}
	s := items[i]
	if !s.Usable() || !s.permits(Policy{Enabled: true}) || s.Name != "运维排查" || s.Body == "" {
		t.Fatalf("unexpected sprout-operations skill state: %+v", s)
	}
	paths, err := s.ResourcePaths()
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"references/config.md",
		"references/local-decision-server.md",
		"references/remote-models.md",
	} {
		if !slices.Contains(paths, want) {
			t.Fatalf("missing resource %s in %v", want, paths)
		}
		body, err := s.ReadResource(want)
		if err != nil || strings.TrimSpace(body) == "" {
			t.Fatalf("read %s: %v", want, err)
		}
	}
}

func TestIconGenerationSkillLoadsWithVersionedTemplate(t *testing.T) {
	items, err := fixturePackages(resources.Reader{}, "../../../extensions/skills", "")
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(items, func(s Skill) bool { return s.ID == "sprout-icon-design" })
	if i < 0 || !items[i].Usable() || items[i].Name != "图标设计" {
		t.Fatal("missing sprout-icon-design skill")
	}
	s := items[i]
	const name = "references/prompt-template.md"
	if _, ok := s.resourceVersions[name]; !ok {
		t.Fatal("unversioned template")
	}
	text, err := s.ReadResource(name)
	if err != nil || !strings.Contains(text, "v2-transparent") || !strings.Contains(text, "pool_8_ball") {
		t.Fatalf("icon generation template unavailable: %v", err)
	}
}

func TestStickerMakingSkillLoads(t *testing.T) {
	items, err := fixturePackages(resources.Reader{}, "../../../extensions/skills", "")
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(items, func(s Skill) bool { return s.ID == "sprout-sticker-design" })
	if i < 0 || !items[i].Usable() || items[i].Name != "表情设计" || items[i].Body == "" {
		t.Fatalf("missing or invalid sprout-sticker-design skill")
	}
}

func TestBundledSkillReferencesAffectVersion(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "sample", "references"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "sample", "SKILL.md"), []byte("---\nname: sample\ndescription: sample\n---\n\nUse references."), 0600); err != nil {
		t.Fatal(err)
	}
	version := func(content string) string {
		if err := os.WriteFile(filepath.Join(root, "sample", "references", "notes.md"), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		s, ok := ParseManaged(os.DirFS(root), resources.Reader{}, root, "sample", true)
		if !ok || !s.Usable() {
			t.Fatal("sample not available")
		}
		return s.Version
	}
	if version("first") == version("second") {
		t.Fatal("reference changed without a revision change")
	}
}
