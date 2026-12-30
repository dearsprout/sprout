package reset

import (
	"context"
	contract "github.com/dearsprout/sprout/internal/features/reset/contract"
	"os"
	"path/filepath"
	"testing"
)

func put(t *testing.T, p string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("sentinel"), 0600); err != nil {
		t.Fatal(err)
	}
}
func TestFilesResetIsInstanceScoped(t *testing.T) {
	home, workspace, outside := t.TempDir(), t.TempDir(), t.TempDir()
	erased := []string{filepath.Join(home, "private/assistant-mailbox/key.json"), filepath.Join(home, "stickers", "file"), filepath.Join(workspace, "one/IDENTITY.md"), filepath.Join(workspace, "one/AGENTS.md"), filepath.Join(workspace, "one/memory/2026-12-16.md"), filepath.Join(home, "work", "index.json"), filepath.Join(home, "assets/avatar", "custom.webp"), filepath.Join(workspace, "one", "note.md"), filepath.Join(workspace, "one/browser", "old.png")}
	kept := []string{filepath.Join(home, "private/mail.json"), filepath.Join(home, "config.yaml"), filepath.Join(home, "overrides/prompts/session/onboarding.md"), filepath.Join(home, "assets/avatar/reference/sprout.webp"), filepath.Join(home, "assets/avatar/reference/original.webp"), filepath.Join(workspace, "two", "note.md"), filepath.Join(workspace, "skins/shared"), filepath.Join(workspace, "search-sources/shared"), filepath.Join(outside, "safe")}
	for _, p := range append(erased, kept...) {
		put(t, p)
	}
	if err := os.Symlink(outside, filepath.Join(workspace, "one/link")); err != nil {
		t.Fatal(err)
	}
	f := Files{home, workspace, "one"}
	for i := 0; i < 2; i++ {
		if err := f.Erase(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	for _, p := range erased {
		if _, err := os.Lstat(p); !os.IsNotExist(err) {
			t.Fatal("not erased", p, err)
		}
	}
	for _, p := range kept {
		if _, err := os.Stat(p); err != nil {
			t.Fatal("lost", p, err)
		}
	}
}
func TestResetRejectsParentAliasBeforeDeletion(t *testing.T) {
	home, workspace := t.TempDir(), t.TempDir()
	put(t, filepath.Join(home, "stickers/image"))
	put(t, filepath.Join(workspace, "other/one/safe"))
	if err := os.Symlink("other", filepath.Join(workspace, "one")); err != nil {
		t.Fatal(err)
	}
	if err := (Files{home, workspace, "one"}).Erase(context.Background()); err == nil {
		t.Fatal("accepted alias")
	}
	if _, err := os.Stat(filepath.Join(home, "stickers/image")); err != nil {
		t.Fatal("partial deletion before validation")
	}
}

func TestResetRejectsDatabaseInsideContentRoot(t *testing.T) {
	home, workspace := t.TempDir(), t.TempDir()
	f := Files{home, workspace, "one"}
	db := filepath.Join(workspace, "one/sprout.db")
	put(t, db)
	alias := filepath.Join(home, "database")
	if err := os.Symlink(db, alias); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{db, alias, filepath.Join(workspace, "one/AGENTS.md")} {
		if err := f.ValidateProtected(path); err == nil {
			t.Fatal("accepted protected database", path)
		}
	}
	if err := f.ValidateProtected(home, workspace, filepath.Join(home, "sprout.db")); err != nil {
		t.Fatal(err)
	}
}
func TestResetJournalPersistsIntent(t *testing.T) {
	j := Journal{t.TempDir()}
	ctx := context.Background()
	s, e := j.Read(ctx)
	if e != nil || s.Epoch != 0 {
		t.Fatal(s, e)
	}
	want := contract.State{Cursor: contract.Cursor{Epoch: 9, AtMS: 1234}, Pending: true}
	if e := j.Write(ctx, want); e != nil {
		t.Fatal(e)
	}
	if s, e = j.Read(ctx); e != nil || s != want {
		t.Fatal(s, e)
	}
	if e := os.WriteFile(filepath.Join(j.Home, "reset-state.json"), []byte("{}junk"), 0600); e != nil {
		t.Fatal(e)
	}
	if _, e = j.Read(ctx); e == nil {
		t.Fatal("corrupt journal accepted")
	}
}
