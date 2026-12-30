package prompts

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/dearsprout/sprout/internal/features/prompts/blocks"
	promptdata "github.com/dearsprout/sprout/internal/features/prompts/contract"
)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
func edit(t *testing.T, dir, id, body string) {
	t.Helper()
	must(t, os.WriteFile(filepath.Join(dir, filepath.FromSlash(id)+".md"), []byte(body), 0600))
}

func TestExplicitPublicationAndPinnedSnapshot(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "overrides", "prompts")
	catalog, err := Open(dir)
	must(t, err)
	if _, err = os.Stat(dir); !os.IsNotExist(err) {
		t.Fatal("startup generated external resources")
	}
	const id = "session/title"
	must(t, Export(dir, id))
	if err = Export(dir, id); err == nil {
		t.Fatal("export overwrote a user file")
	}
	edit(t, dir, id, "Override one")
	before, err := catalog.Reload()
	must(t, err)
	if promptdata.Resolve(WithSnapshot(t.Context(), before), id) != promptdata.Block(id) {
		t.Fatal("draft activated before apply")
	}
	applied, err := Apply(dir)
	must(t, err)
	current, err := catalog.Reload()
	must(t, err)
	if current.Revision() != applied.Revision() {
		t.Fatal("activation differs")
	}
	pinned := WithSnapshot(t.Context(), current)
	edit(t, dir, id, "")
	if _, err = Apply(dir); err == nil {
		t.Fatal("empty prompt accepted")
	}
	restarted, err := Open(dir)
	must(t, err)
	still, err := restarted.Reload()
	must(t, err)
	if promptdata.Resolve(WithSnapshot(t.Context(), still), id) != "Override one" {
		t.Fatal("invalid draft damaged published revision")
	}
	edit(t, dir, id, "Override two")
	_, err = Apply(dir)
	must(t, err)
	next, err := catalog.Reload()
	must(t, err)
	if promptdata.Resolve(WithSnapshot(t.Context(), next), id) != "Override two" || promptdata.Resolve(pinned, id) != "Override one" {
		t.Fatal("snapshot drift")
	}
	raw, err := json.Marshal(current)
	must(t, err)
	must(t, os.RemoveAll(dir))
	restored, err := Decode(raw)
	must(t, err)
	if promptdata.Resolve(WithSnapshot(t.Context(), restored), id) != "Override one" {
		t.Fatal("recovery needs source file")
	}
	fresh, err := catalog.Reload()
	must(t, err)
	if promptdata.Resolve(WithSnapshot(t.Context(), fresh), id) != promptdata.Block(id) {
		t.Fatal("removed override not reset")
	}
}

func TestBundleRejectsUnsafeAndIncompatibleDrafts(t *testing.T) {
	for _, mode := range []string{"unknown", "duplicate", "traversal", "symlink", "base", "utf8", "oversize", "placeholder"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			id := "session/title"
			if mode == "placeholder" {
				id = "process/background-note"
			}
			must(t, Export(dir, id))
			root, err := os.OpenRoot(dir)
			must(t, err)
			defer root.Close()
			m, err := readManifest(root, false)
			must(t, err)
			switch mode {
			case "unknown":
				m.Files[0].ID = "no/such/prompt"
			case "duplicate":
				m.Files = append(m.Files, m.Files[0])
			case "traversal":
				m.Files[0].ID = "../escape"
			case "base":
				m.Files[0].BaseSHA256 = strings.Repeat("0", 64)
			case "symlink":
				must(t, os.Remove(filepath.Join(dir, id+".md")))
				other := filepath.Join(t.TempDir(), "secret")
				must(t, os.WriteFile(other, []byte("must not read"), 0600))
				must(t, os.Symlink(other, filepath.Join(dir, id+".md")))
			case "utf8":
				edit(t, dir, id, string([]byte{255}))
			case "oversize":
				edit(t, dir, id, strings.Repeat("x", maxTemplate+1))
			case "placeholder":
				edit(t, dir, id, "no required variables")
			}
			must(t, writeJSON(root, "manifest.json", m))
			if _, err = Apply(dir); err == nil {
				t.Fatal("invalid draft accepted")
			}
			if _, err = os.Stat(filepath.Join(dir, "active.json")); !os.IsNotExist(err) {
				t.Fatal("failed apply published a file")
			}
		})
	}
}

func TestAtomicBundleAndInstanceIsolation(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	ids := []string{"session/title", "activity/status-title"}
	for _, dir := range []string{a, b} {
		for _, id := range ids {
			must(t, Export(dir, id))
			edit(t, dir, id, "first")
		}
		_, err := Apply(dir)
		must(t, err)
	}
	ca, err := Open(a)
	must(t, err)
	cb, err := Open(b)
	must(t, err)
	var wg sync.WaitGroup
	for range 6 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 30 {
				s, e := ca.Reload()
				if e != nil {
					t.Error(e)
					return
				}
				ctx := WithSnapshot(context.Background(), s)
				if promptdata.Resolve(ctx, ids[0]) != promptdata.Resolve(ctx, ids[1]) {
					t.Error("mixed versions")
				}
			}
		}()
	}
	for i := 0; i < 5; i++ {
		for _, id := range ids {
			edit(t, a, id, strings.Repeat("new", i+1))
		}
		_, err = Apply(a)
		must(t, err)
	}
	wg.Wait()
	sb, err := cb.Reload()
	must(t, err)
	if promptdata.Resolve(WithSnapshot(t.Context(), sb), ids[0]) != "first" {
		t.Fatal("instance leak")
	}
	good, err := ca.Reload()
	must(t, err)
	must(t, os.WriteFile(filepath.Join(a, "active.json"), []byte("broken"), 0600))
	previous, err := ca.Reload()
	if err == nil || previous.Revision() != good.Revision() {
		t.Fatal("invalid publication lost last good revision")
	}
	if _, err = Open(a); err == nil {
		t.Fatal("corrupt active publication silently accepted on startup")
	}
}

func TestSnapshotIntegrityAndCatalogInventory(t *testing.T) {
	raw, err := json.Marshal(Defaults())
	must(t, err)
	var w snapshotWire
	must(t, json.Unmarshal(raw, &w))
	w.Values["session/title"] = "tampered"
	raw, err = json.Marshal(w)
	must(t, err)
	if _, err = Decode(raw); err == nil {
		t.Fatal("corrupt snapshot accepted")
	}
	var catalog []struct {
		ID     string `json:"id"`
		SHA256 string `json:"sha256"`
	}
	source, err := blocks.Files.ReadFile("manifest.json")
	must(t, err)
	must(t, json.Unmarshal(source, &catalog))
	seen := map[string]bool{}
	defaults := Defaults()
	for _, entry := range catalog {
		if seen[entry.ID] {
			t.Fatalf("duplicate %s", entry.ID)
		}
		seen[entry.ID] = true
		body, ok := defaults.values[entry.ID]
		if !ok || sum([]byte(body)) != entry.SHA256 {
			t.Fatalf("stale source provenance: %s", entry.ID)
		}
	}
	for id := range defaults.values {
		if !seen[id] {
			t.Errorf("new prompt needs source manifest: %s", id)
		}
	}
}

func TestResetRetainsDraftAndActivatesDefaults(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "prompts")
	if err := Export(dir, "session/title"); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "session/title.md")
	if err := os.WriteFile(file, []byte("edited title prompt"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Apply(dir); err != nil {
		t.Fatal(err)
	}
	// Reset can remove an invalid draft without publishing it.
	if err := os.WriteFile(file, nil, 0600); err != nil {
		t.Fatal(err)
	}
	s, err := Reset(dir, "session/title", false)
	if err != nil {
		t.Fatal(err)
	}
	if s.Revision() != Defaults().Revision() {
		t.Fatal("override remains")
	}
	if _, err := os.Stat(file); err != nil {
		t.Fatal("draft removed")
	}
	c, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	active, err := c.Reload()
	if err != nil || active.Revision() != s.Revision() {
		t.Fatal("publication differs", err)
	}
}

func TestRecoveryPreservesRetiredBlocksSourcesAndDefinitions(t *testing.T) {
	old := Defaults()
	delete(old.values, "activity/thread")
	delete(old.sources, "activity/thread")
	delete(old.values, "judgment/exec-ordinary")
	delete(old.sources, "judgment/exec-ordinary")
	old.values["session/title"], old.sources["session/title"] = "old title", "workspace"
	old.values["retired/example"], old.sources["retired/example"] = "still pinned", "builtin"
	defs := json.RawMessage(`{"Generation":3,"Revision":"pinned"}`)
	pinned := makeSnapshot(old.values, old.sources).Bind(defs)
	if _, err := FromBlocks(pinned.Blocks()); err == nil {
		t.Fatal("live catalog accepted missing builtins")
	}
	raw, err := json.Marshal(pinned)
	must(t, err)
	resumed, err := Decode(raw)
	must(t, err)
	if resumed.Revision() == pinned.Revision() || string(resumed.Definitions()) != string(defs) ||
		resumed.values["session/title"] != "old title" || resumed.sources["session/title"] != "workspace" ||
		resumed.values["retired/example"] != "still pinned" || resumed.values["activity/thread"] != promptdata.Block("activity/thread") ||
		resumed.values["judgment/exec-ordinary"] != promptdata.Block("judgment/exec-ordinary") {
		t.Fatal("recovery changed the saved definition or skipped new blocks")
	}
	next, err := json.Marshal(resumed)
	must(t, err)
	again, changed, err := Recover(next, func() Snapshot { t.Fatal("second restore consulted live catalog"); return Snapshot{} })
	must(t, err)
	if changed || again.Revision() != resumed.Revision() {
		t.Fatal("repeated recovery changed revision")
	}
	for _, bad := range []string{strings.Replace(string(raw), "still pinned", "tampered", 1), strings.Replace(string(raw), `"pinned"`, `"changed"`, 1), strings.Replace(string(raw), `"workspace"`, `"unknown"`, 1)} {
		if _, err := Decode([]byte(bad)); err == nil {
			t.Fatal("corrupt saved snapshot accepted")
		}
	}
}
