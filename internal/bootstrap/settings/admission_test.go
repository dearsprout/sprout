package settings

import (
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	sqlitepkg "github.com/dearsprout/sprout/internal/adapters/sqlite"
	policies "github.com/dearsprout/sprout/internal/bootstrap/policies"
	"github.com/dearsprout/sprout/internal/config"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	prompt "github.com/dearsprout/sprout/internal/features/prompts"
	promptdata "github.com/dearsprout/sprout/internal/features/prompts/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
)

func TestAdmissionFreezesDefinitionsBeforeClaim(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	cfg := config.Config{InstanceID: "0123456789abcdef0123456789abcdef", Home: home, WorkspaceDir: filepath.Join(home, "workspace"), CacheRoot: filepath.Join(home, "cache")}
	for _, dir := range []string{"workspace/agents", "workspace/prompts", "workspace/search-sources"} {
		if err := os.MkdirAll(filepath.Join(home, dir), 0700); err != nil {
			t.Fatal(err)
		}
	}
	prompts, err := prompt.Open(filepath.Join(home, "overrides", "prompts"))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(home, "test.db")
	db, err := sqlitepkg.Open(ctx, path, policies.New())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = db.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	edit := func(v string) {
		for name, data := range map[string]string{"agents/chat.md": "---\namends: chat\ndescription: " + v + "\nprompts: [extra]\n---\n", "prompts/extra.md": v} {
			if err := os.WriteFile(filepath.Join(cfg.WorkspaceDir, name), []byte(data), 0600); err != nil {
				t.Fatal(err)
			}
		}
	}
	edit("first")
	live, stop, err := LoadExtensions(ctx, &ModelRoutes{Config: Options{Config: cfg}}, prompts, nil, slog.Default(), SearchDeps{})
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	db.SetAdmissionSnapshot(func() json.RawMessage { return live.Load().Payload })
	session, err := db.CreateSession(ctx, chatdata.SessionInput{Title: "test"})
	if err != nil {
		t.Fatal(err)
	}
	w, err := db.Submit(ctx, workdata.Submission{SessionID: session.ID, Text: "test"})
	if err != nil {
		t.Fatal(err)
	}
	first := live.Load().search
	search := LiveSearch{Current: live}
	if !search.Available("news") || search.Available("fresh") {
		t.Fatal("unexpected embedded sources")
	}
	if err := os.WriteFile(filepath.Join(cfg.WorkspaceDir, "search-sources/github.yaml"), []byte("id: github\namends: github\nverticals: [fresh]\n"), 0600); err != nil {
		t.Fatal(err)
	}
	edit("second")
	deadline := time.Now().Add(8 * time.Second)
	for live.Load().Agents["chat"].Agent.Description != "second" || !search.Available("fresh") {
		if time.Now().After(deadline) {
			t.Fatal("reload failed")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if first.Available("fresh") || first == live.Load().search {
		t.Fatal("reload mutated an in-flight source generation")
	}
	current, err := prompts.Reload()
	if err != nil || current.Revision() != live.Load().Snapshot.Revision() {
		t.Fatal("standalone readers must see the whole published generation", err)
	}
	db.Close()
	reopened, err := sqlitepkg.Open(ctx, path, policies.New())
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	raw, err := reopened.WorkPrompts(ctx, session.ID, w.ID)
	if err != nil {
		t.Fatal(err)
	}
	snap, err := prompt.Decode(raw)
	if err != nil {
		t.Fatal(err)
	}
	pinned := prompt.WithSnapshot(ctx, snap)
	for _, id := range []string{"app-builder/review-content", "app-builder/review-security", "app-builder/review-repair", "app-builder/review-static", "app-builder/review-dynamic"} {
		if body := promptdata.Resolve(pinned, id); body == "" || body != promptdata.Block(id) {
			t.Fatalf("review block missing from admission snapshot: %s", id)
		}
	}
	defs, err := restoreAgents(cfg, nil)(snap)
	if err != nil {
		t.Fatal(err)
	}
	a := defs["chat"].Agent
	if a.Description != "first" || len(a.Prompts) != 1 || a.Prompts[0].Body != "first" {
		t.Fatal("admission changed")
	}
}
