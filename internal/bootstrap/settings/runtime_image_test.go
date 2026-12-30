package settings

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/bootstrap/testdata/runtimetest"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	"github.com/dearsprout/sprout/internal/bootstrap/tools"
	artifacts "github.com/dearsprout/sprout/internal/features/artifacts/contract"
	"github.com/dearsprout/sprout/internal/features/identity"
	"github.com/dearsprout/sprout/internal/features/modelsettings"
	data "github.com/dearsprout/sprout/internal/features/modelsettings/contract"
	work "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/agent/observation"
	"github.com/dearsprout/sprout/internal/runtime/engine/external"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/runtime/tool"
	"github.com/dearsprout/sprout/internal/shared/media"
	"github.com/dearsprout/sprout/internal/shared/quota"
	server "github.com/dearsprout/sprout/internal/transport/http"
)

func TestImageRuntimeSettings(t *testing.T) {
	bin := runtimetest.ImageFixture(t)
	source, svc, _ := testModelSettings(t, `version: 1
model_providers:
  pictures: {protocol: image_generation, base_url: "https://example.org/images", api_key: dummy, models: [still, photo]}
roles:
  image: {provider: pictures, model: still}
runtimes:
  other: {type: qoder, path: /missing/qoder}
  disabled: {type: antigravity, path: /missing/agy}
`)
	db, ctx := sqltest.Database(t)
	h := server.New(db, server.Config{ModelSettings: svc})
	read := func() modelsettings.Snapshot {
		var snap modelsettings.Snapshot
		raw := sqltest.SettingsRequest(t, h, "POST", modelsPath+"/refresh?runtimes=1", "", 200)
		sqltest.Require(t, json.Unmarshal([]byte(raw), &snap))
		return snap
	}
	snap := read()
	if !snap.Runtimes[1].ImageGeneration || snap.Runtimes[1].ImageGenerationReason != "" || snap.Runtimes[2].ImageGeneration || snap.Runtimes[2].ImageGenerationReason == "" {
		t.Fatal(snap.Runtimes)
	}
	rev := snap.Revision
	patch := func(changes string, status int) modelsettings.Snapshot {
		t.Helper()
		raw := sqltest.SettingsRequest(t, h, "PATCH", modelsPath+"/roles/image", fmt.Sprintf(`{"revision":%d,%s}`, rev, changes), status)
		var result modelsettings.Snapshot
		if status == 200 {
			sqltest.Require(t, json.Unmarshal([]byte(raw), &result))
		}
		return result
	}
	const selectRuntime = `"assignment":{"runtime":"codex"}`
	patch(`"assignment":{"runtime":"absent"}`, 404)
	patch(`"assignment":{"runtime":"other"}`, 400)
	patch(`"assignment":{"runtime":"codex","modelId":"vision"}`, 400)
	sqltest.Require(t, os.WriteFile(bin+".disabled", nil, 0600))
	patch(selectRuntime, 422)
	if read().Runtimes[1].ImageGeneration || source.Current().Revision != rev {
		t.Fatal("unsupported capability accepted")
	}
	sqltest.Require(t, os.Remove(bin+".disabled"))
	next := patch(selectRuntime, 200)
	a := next.Assignments[6]
	if a.ID != data.Image || !a.Editable || a.Explicit.Runtime != "codex" || a.Effective != a.Explicit || len(next.Runtimes) > 0 || source.ImageProtocol(ctx) != media.RuntimeImage {
		t.Fatal(a)
	}
	patch(selectRuntime, 409)
	rev = next.Revision
	if !slices.Contains(read().Runtimes[1].Roles, data.Image) {
		t.Fatal("missing runtime role")
	}
	old := source.Catalogs.Load().Snapshot
	next = patch(`"providerId":"pictures","modelId":"photo"`, 200)
	a = next.Assignments[6]
	if a.Explicit != (data.Selection{}) || a.Effective.ProviderID != "pictures" || a.Effective.ModelID != "photo" || source.ImageProtocol(ctx) != "image_generation" {
		t.Fatal(a)
	}
	cfg := source.Catalogs.Load().Routes.Config
	before, err := restoreAgents(cfg.Config, nil)(old)
	sqltest.Require(t, err)
	if before["chat"].ImageModel.Runtime != "codex" || cfg.Runtimes["codex"].Type != "codex" {
		t.Fatal("lost pinned image runtime")
	}
}

func TestImageRuntimeToolsAndQuota(t *testing.T) {
	bin := runtimetest.ImageFixture(t)
	source, _, path := testModelSettings(t, "version: 1\nruntimes: {private: {type: codex, path: "+bin+"}}\nroles: {image: {runtime: private}}\n")
	db, ctx := sqltest.Database(t)
	routes := source.Catalogs.Load().Routes
	var err error
	source.Availability, err = modelsettings.OpenAvailability(ctx, db, routes.AvailabilityConfig(), FileStamp(path))
	sqltest.Require(t, err)
	routes.Bind(source.Availability, nil)
	home := t.TempDir()
	registry := tools.New(db, nil, nil, identity.NewDocuments(home), nil, nil, tools.WithWorkspaceFiles(sqltest.Workspace(t)), tools.WithImageGenerator(source), tools.WithAvatarAssets(identity.NewAssets(home)), tools.WithAvatarModel(func(_ context.Context, check bool, _ observation.Task) (string, error) {
		if check {
			return `{"pass":true,"severity":0,"problem":""}`, nil
		}
		return `{"species":"object","has_limbs":false,"style_locked":false,"color_locked":false,"options":[{"title":"杯子","summary":"蓝色","prompt":"cup"}],"note":""}`, nil
	}))
	if !registry.HasImages(ctx) || len(routes.Config.ModelProviders) != 0 {
		t.Fatal("requires provider")
	}
	primary, err := db.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	_, err = db.Submit(ctx, work.Submission{Kind: "chat", SessionID: primary.ID, Text: "杯子"})
	sqltest.Require(t, err)
	w, err := db.Claim(ctx, "image", time.Minute)
	sqltest.Require(t, err)
	invoke := func(name, args string) string {
		return sqltest.Invoke(registry, ctx, w, tool.Call{ToolCall: llm.ToolCall{ID: name, Name: name, Arguments: args}})
	}
	reply := invoke(artifacts.GenerateArtifactImage, `{"path":"cup.jpg","prompt":"cup"}`)
	list, err := db.Artifacts(ctx, primary.ID)
	sqltest.Require(t, err)
	if len(list) != 1 {
		t.Fatal(reply)
	}
	_, body, err := db.ArtifactContent(ctx, primary.ID, list[0].ID, false)
	sqltest.Require(t, err)
	if _, kind, err := image.DecodeConfig(bytes.NewReader(body)); err != nil || kind != "jpeg" {
		t.Fatal(kind, err)
	}
	if got := invoke("avatar.get", "{}"); !strings.Contains(got, `"image_references":true`) {
		t.Fatal(got)
	}
	if got := invoke("avatar.create", `{"user_request":"蓝杯","num_options":1,"reference_images":["workspace/your_files/cup.jpg"]}`); !strings.Contains(got, "awaiting_user") {
		t.Fatal(got)
	}
	_, err = source.GenerateImage(ctx, media.ImageRequest{Prompt: "quota", Format: "png"})
	at := routes.Settings.RuntimeSources[0].ResumeAt()
	if !errors.Is(err, media.ErrImageQuota) || !strings.Contains(err.Error(), "2033") || at == nil || at.Unix() != 2000000000 || quota.Available(source.Background(ctx), "@image") {
		t.Fatal(err, at)
	}
	if _, err := source.GenerateImage(source.Background(ctx), media.ImageRequest{Prompt: "cup", Format: "png"}); !errors.Is(err, quota.ErrPaused) {
		t.Fatal(err)
	}
}

type failedImageDriver struct{ err error }

func (f failedImageDriver) GenerateImage(context.Context, external.ImageRequest) ([]byte, error) {
	return []byte("invalid"), f.err
}

func TestRuntimeImageErrors(t *testing.T) {
	for _, tc := range []struct{ err, want error }{
		{external.NotInstalled, media.ErrImageUnavailable},
		{external.NotLoggedIn, media.ErrImageUnavailable},
		{external.ImageUnsupported, media.ErrImageUnavailable},
		{external.ImageFileUnavailable, media.ErrImageFailed},
		{context.Canceled, context.Canceled},
		{context.DeadlineExceeded, media.ErrImageTimeout},
		{external.Interrupted, media.ErrImageFailed},
		{nil, media.ErrImageFailed},
	} {
		_, err := generateRuntimeImage(t.Context(), failedImageDriver{tc.err}, media.ImageRequest{Prompt: "x", Format: "png"})
		if !errors.Is(err, tc.want) || media.ImageGenerationError(err) == nil || media.RetryImage(err) {
			t.Fatal(tc.err, err)
		}
	}
}
