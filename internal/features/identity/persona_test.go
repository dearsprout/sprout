package identity

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dearsprout/sprout/internal/capabilities/sandbox/persona"
	identitydata "github.com/dearsprout/sprout/internal/features/identity/contract"
	promptdata "github.com/dearsprout/sprout/internal/features/prompts/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func TestEnsurePersonaPreservesExistingDocumentsIncludingEmpty(t *testing.T) {
	for _, content := range []string{"", "# 自己写的内容\r\n"} {
		home := t.TempDir()
		docs := NewDocuments(home)
		versions := map[persona.PersonaDocumentID]string{}
		for _, id := range persona.IDs() {
			doc, err := docs.SavePersonaDocument(id, content, "missing")
			if err != nil {
				t.Fatal(err)
			}
			versions[id] = doc.Version
		}
		if err := NewDocuments(home).EnsurePersona(t.Context()); err != nil {
			t.Fatal(err)
		}
		for id, version := range versions {
			got, err := docs.ReadPersonaDocument(id)
			if err != nil || !got.Exists || got.Version != version || got.Markdown != content {
				t.Fatalf("existing %s changed: %+v %v", id, got, err)
			}
		}
	}
}

func TestIdentityTemplateDoesNotChooseAName(t *testing.T) {
	docs := NewDocuments(t.TempDir())
	if err := docs.EnsurePersona(t.Context()); err != nil {
		t.Fatal(err)
	}
	if p, err := docs.Read(); err != nil || p != (identitydata.Profile{Name: identitydata.DefaultName}) {
		t.Fatalf("template hints became profile values: %+v %v", p, err)
	}
	vibe := "清爽"
	if _, err := docs.Update(Update{Vibe: &vibe}); err != nil {
		t.Fatal(err)
	}
	if named, err := docs.HasSavedName(); err != nil || named {
		t.Fatal("a vibe choice must not complete naming", named, err)
	}
	name := "小芽"
	if _, err := docs.Update(Update{Name: &name}); err != nil {
		t.Fatal(err)
	}
	if named, err := docs.HasSavedName(); err != nil || !named {
		t.Fatal(named, err)
	}
	doc, err := docs.ReadPersonaDocument(persona.IdentityDocument)
	_, body, parseErr := parseIdentity([]byte(promptdata.Block("memory/identity")))
	if parseErr != nil || len(body) == 0 {
		t.Fatal("missing identity template body", parseErr)
	}
	if err != nil || !strings.HasSuffix(doc.Markdown, string(body)) || !strings.Contains(doc.Markdown, "name: 小芽") {
		t.Fatal(doc, err)
	}
	filled := strings.NewReplacer("_（几句话写明待人处事的底色与分寸）_", "细心",
		"_（选一个代表自己的表情符号，可留空）_", "🌱").Replace(doc.Markdown)
	if _, err := docs.SavePersonaDocument(persona.IdentityDocument, filled, doc.Version); err != nil {
		t.Fatal(err)
	}
	if p, err := docs.Read(); err != nil || p.Name != name || p.Character != "细心" || p.Vibe != vibe || p.Emoji != "🌱" {
		t.Fatal(p, err)
	}
}

func TestPersonaDocumentsRawAndStructuredEdits(t *testing.T) {
	docs := NewDocuments(t.TempDir())
	absent, err := docs.ReadPersonaDocument(persona.IdentityDocument)
	if err != nil || absent.Exists || !absent.Editable || absent.Filename != "IDENTITY.md" || absent.Version == "" || absent.ModifiedAt != nil {
		t.Fatalf("missing identity: %+v %v", absent, err)
	}
	original := "---\r\nname: 青芽 # keep this\r\nprivate: [keep, exact]\r\n---\r\n# 原件\r\n"
	saved, err := docs.SavePersonaDocument(persona.IdentityDocument, original, absent.Version)
	if err != nil || saved.Markdown != original || !saved.Exists || saved.Version == absent.Version || saved.ModifiedAt == nil {
		t.Fatalf("saved identity: %+v %v", saved, err)
	}
	retry, err := docs.SavePersonaDocument(persona.IdentityDocument, original, absent.Version)
	if err != nil || retry.Version != saved.Version || !retry.ModifiedAt.Equal(*saved.ModifiedAt) {
		t.Fatalf("retried save: %+v %v", retry, err)
	}
	name := "小芽"
	if _, err := docs.Update(Update{Name: &name}); err != nil {
		t.Fatal(err)
	}
	if _, err := docs.SavePersonaDocument(persona.IdentityDocument, original, saved.Version); !errors.Is(err, persona.ErrPersonaDocumentChanged) {
		t.Fatalf("a stale raw save after a profile edit returned %v", err)
	}
	current, err := docs.ReadPersonaDocument(persona.IdentityDocument)
	if err != nil {
		t.Fatal(err)
	}
	for _, markdown := range []string{"---\nname: [broken\n", "---\nname: []\n---\n", "---\nname: one\nName: two\n---\n", "embedded\x00NUL", string([]byte{0xff})} {
		if _, err := docs.SavePersonaDocument(persona.IdentityDocument, markdown, current.Version); !errors.Is(err, recorderr.ErrInvalid) {
			t.Fatalf("invalid identity %q returned %v", markdown, err)
		}
	}
	p, err := docs.Read()
	if err != nil || p.Name != name {
		t.Fatalf("invalid edits changed the profile: %+v %v", p, err)
	}
	after, err := docs.ReadPersonaDocument(persona.IdentityDocument)
	if err != nil || after.Version != current.Version || after.Markdown != current.Markdown {
		t.Fatalf("invalid edits modified the source: %+v %v", after, err)
	}
}

func TestPersonaConcurrentWritesAndUnsafeFiles(t *testing.T) {
	home := t.TempDir()
	docs := NewDocuments(home)
	initial, err := docs.ReadPersonaDocument(persona.SoulDocument)
	if err != nil {
		t.Fatal(err)
	}
	results := make(chan error, 2)
	start := make(chan struct{})
	for _, markdown := range []string{"# 温和", "# 简洁"} {
		go func() {
			<-start
			_, err := docs.SavePersonaDocument(persona.SoulDocument, markdown, initial.Version)
			results <- err
		}()
	}
	close(start)
	var ok, conflicts int
	for range 2 {
		switch err := <-results; {
		case err == nil:
			ok++
		case errors.Is(err, persona.ErrPersonaDocumentChanged):
			conflicts++
		default:
			t.Fatal(err)
		}
	}
	if ok != 1 || conflicts != 1 {
		t.Fatalf("parallel writes: %d succeeded, %d conflicts", ok, conflicts)
	}
	outside := filepath.Join(t.TempDir(), "outside.txt")
	if err := os.WriteFile(outside, []byte("outside secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(home, "MEMORY.md")); err != nil {
		t.Fatal(err)
	}
	if got, err := docs.ReadPersonaDocument(persona.MemoryDocument); err == nil || got.Markdown != "" {
		t.Fatalf("read symlink: %+v %v", got, err)
	}
	if _, err := docs.SavePersonaDocument(persona.MemoryDocument, "replacement", "missing"); err == nil {
		t.Fatal("saved over a symlink")
	}
	if outsideBytes, err := os.ReadFile(outside); err != nil || string(outsideBytes) != "outside secret" {
		t.Fatalf("changed the symlink target: %q %v", outsideBytes, err)
	}
	if err := os.Mkdir(filepath.Join(home, "IDENTITY.md"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := docs.Read(); err == nil {
		t.Fatal("read a non-regular identity file")
	}
}

func TestContextDocumentsIncludesStructuredIdentityAndFailsAtomically(t *testing.T) {
	home := t.TempDir()
	docs := NewDocuments(home)
	initial, err := docs.ReadPersonaDocument(persona.IdentityDocument)
	if err != nil {
		t.Fatal(err)
	}
	raw := "---\nname: Example\nvibe: calm\n---\nBody"
	saved, err := docs.SavePersonaDocument(persona.IdentityDocument, raw, initial.Version)
	if err != nil {
		t.Fatal(err)
	}
	notes, err := docs.ReadContextDocuments()
	if err != nil || notes.Identity != raw {
		t.Fatalf("structured identity lost: %+v %v", notes, err)
	}
	updated := "---\nname: Revised\nvibe: calm\n---\nBody"
	if _, err := docs.SavePersonaDocument(persona.IdentityDocument, updated, saved.Version); err != nil {
		t.Fatal(err)
	}
	notes, err = docs.ReadContextDocuments()
	if err != nil || notes.Identity != updated {
		t.Fatal("structured edit not observed")
	}
	outside := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(outside, []byte("never read"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(home, "MEMORY.md")); err != nil {
		t.Fatal(err)
	}
	notes, err = docs.ReadContextDocuments()
	if err == nil || notes != (identitydata.PersonaMarkdown{}) {
		t.Fatal("partial snapshot escaped", notes, err)
	}
}

func TestPersonaBatchChecksAllVersionsBeforeArchiveOrWrite(t *testing.T) {
	docs := NewDocuments(t.TempDir())
	before, err := docs.ReadPersonaBatch(persona.MemoryDocument, persona.UserDocument)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = docs.SavePersonaDocument(persona.UserDocument, "手动修改", before[1].Version); err != nil {
		t.Fatal(err)
	}
	archived := false
	err = docs.CommitPersonaBatch(t.Context(), before, func(int) (string, error) { return "整理结果", nil }, func() error { archived = true; return nil })
	if !errors.Is(err, persona.ErrPersonaDocumentChanged) || archived {
		t.Fatalf("conflict=%v archived=%v", err, archived)
	}
	after, err := docs.ReadPersonaBatch(persona.MemoryDocument, persona.UserDocument)
	if err != nil || after[0].Exists || after[1].Markdown != "手动修改" {
		t.Fatalf("partial update: %+v, %v", after, err)
	}
}
