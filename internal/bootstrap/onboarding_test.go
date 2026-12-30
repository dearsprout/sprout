package bootstrap

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/bootstrap/settings"
	"github.com/dearsprout/sprout/internal/bootstrap/testdata/runtimetest"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	"github.com/dearsprout/sprout/internal/features/modelsettings"
	data "github.com/dearsprout/sprout/internal/features/modelsettings/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
)

func TestCodexOnboardingWelcomeAndChat(t *testing.T) {
	bin := runtimetest.ImageFixture(t)
	sqltest.Require(t, os.WriteFile(bin+".onboarding", nil, 0600))
	home := t.TempDir()
	path := filepath.Join(home, "config.yaml")
	sqltest.Require(t, os.WriteFile(path, []byte("version: 1\nruntimes: {qoder: {type: qoder, path: /absent/qoder}, antigravity: {type: antigravity, path: /absent/agy}}\n"), 0600))
	for _, sub := range []string{"workspace"} {
		sqltest.Require(t, os.MkdirAll(filepath.Join(home, sub), 0700))
	}
	opts := map[string]string{"SPROUT_ROLES": "", "SPROUT_MODEL_PROVIDERS": "", "SPROUT_SECURITY": "", "SPROUT_DATABASE_PATH": filepath.Join(home, "test.db"), "SPROUT_WORKSPACE_DIR": filepath.Join(home, "workspace"), "SPROUT_CACHE_DIR": filepath.Join(home, "cache"), "SPROUT_LISTEN": "127.0.0.1:0"}
	cfg, err := settings.Load(home, path, opts)
	sqltest.Require(t, err)
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	sqltest.Require(t, cfg.InitializeInstance())
	g := generation{cfg: cfg, log: slog.Default()}
	defer g.close()
	defer cancel()
	sqltest.Require(t, g.openModels())
	sqltest.Require(t, g.openStorage(ctx))
	sqltest.Require(t, g.configureBrowser(ctx, cancel))
	sqltest.Require(t, g.publishModels(ctx, &cfg))
	sqltest.Require(t, g.openWorkspace(ctx))
	g.configureVoice(ctx)
	sqltest.Require(t, g.configureConnectors(ctx))
	sqltest.Require(t, g.configureAssistant(ctx))
	g.configureNotifications()
	h := g.handler("")
	_, err = g.store.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	var snap modelsettings.Snapshot
	raw := sqltest.SettingsRequest(t, h, "POST", "/api/v1/onboarding/models", fmt.Sprintf(`{"revision":%d,"runtime":"codex"}`, g.live.Current().Revision), 200)
	sqltest.Require(t, json.Unmarshal([]byte(raw), &snap))
	if len(snap.Accounts) != 0 || len(snap.Runtimes) != 4 || len(snap.Runtimes[1].Roles) != 7 || !slices.Equal(g.settings.TextModels(), []string{"vision"}) {
		t.Fatal(snap)
	}
	for _, a := range snap.Assignments {
		if a.Effective.Runtime != "codex" || a.Parent != "" && a.Explicit != (data.Selection{}) {
			t.Fatal(a)
		}
	}
	sqltest.SettingsRequest(t, h, "GET", "/api/v1/onboarding", "", 200)
	sqltest.SettingsRequest(t, h, "POST", "/api/v1/onboarding/start", "{}", 200)
	done := make(chan error, 1)
	go func() { done <- g.rt.Run(ctx) }()
	defer func() { cancel(); <-done }()
	state, err := g.store.Onboarding(ctx)
	sqltest.Require(t, err)
	for deadline := time.Now().Add(9 * time.Second); time.Now().Before(deadline) && state.Phase != "awaiting_name"; {
		time.Sleep(25 * time.Millisecond)
		state, err = g.store.Onboarding(ctx)
		sqltest.Require(t, err)
	}
	if state.Phase != "awaiting_name" {
		t.Fatal(state)
	}
	w, err := g.store.Submit(ctx, workdata.Submission{SessionID: state.SessionID, Text: "fixture", ModelRequest: &workdata.ModelRequest{Candidates: g.settings.TextModels()}})
	sqltest.Require(t, err)
	for deadline := time.Now().Add(9 * time.Second); time.Now().Before(deadline) && w.Result == "" && w.Error == ""; {
		time.Sleep(25 * time.Millisecond)
		w, err = g.store.WorkByID(ctx, state.SessionID, w.ID)
		sqltest.Require(t, err)
	}
	if w.Model != "vision" || w.Result != "answer" {
		t.Fatal(w.Model, w.State, w.Result, w.Error)
	}
	saved, err := g.settings.Create(ctx, snap.Revision, data.NewAccount{VendorID: "bailian", APIKey: "test-value"})
	sqltest.Require(t, err)
	if !reflect.DeepEqual(saved.Settings.Assignments, snap.Assignments) || !slices.Equal(saved.Settings.Accounts[0].Roles, []data.Role{data.Speech, data.Call, data.Video}) {
		t.Fatal(saved.Settings)
	}
}
