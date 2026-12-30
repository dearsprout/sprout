package bootstrap

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/bootstrap/settings"
	"github.com/dearsprout/sprout/internal/bootstrap/testdata/runtimetest"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	data "github.com/dearsprout/sprout/internal/features/modelsettings/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/agent/observation"
	"github.com/dearsprout/sprout/internal/runtime/engine/external"
	p "github.com/dearsprout/sprout/internal/security/review/permission"
	"github.com/dearsprout/sprout/internal/shared/quota"
)

func TestExternalOnlyGeneration(t *testing.T) {
	bin := runtimetest.ACPFixture(t)
	home := t.TempDir()
	path := filepath.Join(home, "config.yaml")
	raw := "version: 1\nruntimes: {test: {type: qoder, path: " + bin + "}}\nroles: {main: {runtime: test, model: primary, thinking: low}}\n"
	sqltest.Require(t, os.WriteFile(path, []byte(raw), 0600))
	for _, sub := range []string{"workspace"} {
		sqltest.Require(t, os.MkdirAll(filepath.Join(home, sub), 0700))
	}
	opts := map[string]string{"SPROUT_ROLES": "", "SPROUT_MODEL_PROVIDERS": "", "SPROUT_SECURITY": "", "SPROUT_DATABASE_PATH": filepath.Join(home, "test.db"), "SPROUT_WORKSPACE_DIR": filepath.Join(home, "workspace"), "SPROUT_CACHE_DIR": filepath.Join(home, "cache"), "SPROUT_LISTEN": "127.0.0.1:0"}
	cfg, err := settings.Load(home, path, opts)
	sqltest.Require(t, err)
	if len(cfg.TextProviders) != 0 || len(cfg.ModelProviders) != 0 || settings.ModelConfiguration(cfg) != nil {
		t.Fatal("unexpected fallback")
	}
	ctx, cancel := context.WithCancel(t.Context())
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
	if g.live.Available() || g.live.VideoAvailable(ctx) || g.live.ImageProtocol(ctx) != "" || g.live.Catalogs.Load().Routes.Call != nil || g.live.Catalogs.Load().Routes.ASR != nil {
		t.Fatal("unexpected media route")
	}
	if got := sqltest.SettingsRequest(t, h, "GET", "/api/v1/models", "", 200); strings.TrimSpace(got) != `["primary"]` {
		t.Fatal(got)
	}
	for _, id := range []string{"chat", "subagent", "feed", "goal_bookkeeping", "activity", "browser"} {
		reply, err := g.rt.ObserveCurrent(ctx, id, func(context.Context) observation.Task {
			return observation.Task{Input: []agent.Item{agent.Text("user", "fixture")}}
		})
		if err != nil || reply.Message.Text() != "primary" {
			t.Fatal(id, err, reply.Message.Text())
		}
	}
	routes := g.live.Catalogs.Load().Routes
	_, reviewers, err := settings.SecurityServices(cfg, nil, runtimetest.ReviewPrompts{}, nil, nil, g.client)
	sqltest.Require(t, err)
	reviewCtx := agent.WithSnapshot(ctx, agent.Snapshot{Cursor: agent.Checkpoint{Runtime: "test", Model: "primary"}})
	reviewCtx = context.WithValue(reviewCtx, settings.ReviewDriverKey{}, map[string]external.Driver{"test": routes.Driver("test")})
	decision, err := reviewers.User(reviewCtx, p.UserReview{Operation: "test"})
	if err != nil || decision != p.AskUser {
		t.Fatal(decision, err)
	}
	if decision, err = reviewers.Website(reviewCtx, p.WebsiteReview{UserRequest: "test"}); err != nil || decision != p.AskUser {
		t.Fatal(decision, err)
	}
	if _, err = reviewers.User(ctx, p.UserReview{}); err == nil {
		t.Fatal("unbound review borrowed an external driver")
	}
	_, err = g.store.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	sqltest.SettingsRequest(t, h, "POST", "/api/v1/onboarding/start", `{}`, 200)
	state, err := g.store.Onboarding(ctx)
	sqltest.Require(t, err)
	if state.WorkID == "" {
		t.Fatal(state)
	}
	// An admitted welcome must still run on primary after hot publication.
	_, err = g.settings.Assign(ctx, g.live.Current().Revision, data.Main, data.Selection{Runtime: "test", ModelID: "second", Thinking: "high"})
	sqltest.Require(t, err)
	if !slices.Equal(g.settings.TextModels(), []string{"second"}) {
		t.Fatal("stale default")
	}
	done := make(chan error, 1)
	go func() { done <- g.rt.Run(ctx) }()
	defer func() { cancel(); <-done }()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		state, err = g.store.Onboarding(ctx)
		sqltest.Require(t, err)
		if state.Phase == "awaiting_name" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if state.Phase != "awaiting_name" {
		t.Fatal(state)
	}
	w, err := g.store.Submit(ctx, workdata.Submission{SessionID: state.SessionID, Text: "fixture", ModelRequest: &workdata.ModelRequest{Candidates: g.settings.TextModels()}})
	sqltest.Require(t, err)
	deadline = time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) && w.Result == "" && w.Error == "" {
		time.Sleep(20 * time.Millisecond)
		w, err = g.store.WorkByID(ctx, state.SessionID, w.ID)
		sqltest.Require(t, err)
	}
	if w.Model != "second" || w.Result != "second" {
		t.Fatal("new work", w.Model, w.State, w.Result, w.Error)
	}
	routes.Quota[settings.RuntimeKey("test")].Report(quota.ErrExhausted)
	if g.live.Availability.Available(settings.RuntimeKey("test")) || routes.Settings.RuntimeSources[1].ResumeAt() == nil {
		t.Fatal("missing pause")
	}
	routes.Quota[settings.RuntimeKey("test")].Report(nil)
	if routes.Settings.RuntimeSources[1].ResumeAt() != nil {
		t.Fatal("stale pause")
	}
}

func TestMain(m *testing.M) { runtimetest.Main(m) }
