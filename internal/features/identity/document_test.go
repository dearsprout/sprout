package identity

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dearsprout/sprout/internal/capabilities/sandbox/persona"
	identitydata "github.com/dearsprout/sprout/internal/features/identity/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func TestDocumentPreservesLegacyIdentity(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, "IDENTITY.md")
	original := "---\nowner: private\n---\n# Identity\n\n- **Name:** 小苗\n- **Vibe:** 安静\n- **Character:** _(an AI? a familiar?)_\n\nMy notes.\n"
	if err := os.WriteFile(path, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}
	documents := NewDocuments(home)
	initial, err := documents.Read()
	if err != nil || initial.Name != "小苗" || initial.Vibe != "安静" || initial.Character != "" {
		t.Fatalf("initial profile = %+v, %v", initial, err)
	}
	name, empty := " 新昵称 ", ""
	updated, err := documents.Update(Update{Name: &name, Vibe: &empty})
	if err != nil || updated.Name != "新昵称" || updated.Vibe != "" {
		t.Fatalf("updated profile = %+v, %v", updated, err)
	}
	if reloaded, err := NewDocuments(home).Read(); err != nil || reloaded != updated {
		t.Fatalf("reloaded profile = %+v, %v", reloaded, err)
	}
	contents, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(contents), "owner: private") || !strings.HasSuffix(string(contents), "My notes.\n") {
		t.Fatalf("document did not preserve unrelated content: %s (%v)", contents, err)
	}
	invalid := "新昵称\nAnother heading"
	if _, err := documents.Update(Update{Name: &invalid}); !errors.Is(err, recorderr.ErrInvalid) {
		t.Fatalf("invalid nickname = %v", err)
	}
	if current, err := os.ReadFile(path); err != nil || string(current) != string(contents) {
		t.Fatalf("invalid update changed the document: %s (%v)", current, err)
	}
}

func TestHasSavedNameDoesNotConfuseBodyWithChoice(t *testing.T) {
	docs := NewDocuments(t.TempDir())
	if known, err := docs.HasSavedName(); err != nil || known {
		t.Fatal(known, err)
	}
	initial, err := docs.ReadPersonaDocument(persona.IdentityDocument)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = docs.SavePersonaDocument(persona.IdentityDocument, "# Notes\nSome prose.", initial.Version); err != nil {
		t.Fatal(err)
	}
	if known, err := docs.HasSavedName(); err != nil || known {
		t.Fatal(known, err)
	}
	name := identitydata.DefaultName
	if _, err = docs.Update(Update{Name: &name}); err != nil {
		t.Fatal(err)
	}
	if known, err := docs.HasSavedName(); err != nil || !known {
		t.Fatal(known, err)
	}
}
