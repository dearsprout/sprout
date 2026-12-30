package settings

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	inference "github.com/dearsprout/sprout/internal/adapters/model"
	"github.com/dearsprout/sprout/internal/bootstrap/roles"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	"github.com/dearsprout/sprout/internal/features/assistant"
	"github.com/dearsprout/sprout/internal/features/modelsettings"
	prompt "github.com/dearsprout/sprout/internal/features/prompts"
	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/agent/observation"
	"github.com/dearsprout/sprout/internal/runtime/engine/builtin"
	"github.com/dearsprout/sprout/internal/shared/media"
)

func TestAvatarWorkerSnapshotAndUsage(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/images":
			fmt.Fprint(w, `{"data":[{"b64_json":"cG5n"}]}`)
		case "/v1/chat/completions":
			fmt.Fprint(w, `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"ok"}}],"usage":{"prompt_tokens":11,"completion_tokens":4}}`)
		default:
			t.Error("unexpected route", r.URL.Path)
		}
	}))
	defer upstream.Close()
	raw := strings.Replace(providersFixture, "https://example.org", upstream.URL, 1)
	raw = strings.Replace(raw, "\nroles:\n", fmt.Sprintf(`
  pictures: {protocol: image_generation, base_url: "%s/images", api_key: fixture, models: [still]}
roles:
  image: {provider: pictures, model: still}
`, upstream.URL), 1)
	source, _, _ := testModelSettings(t, raw)
	s, ctx := sqltest.Database(t)
	source.Observe = modelsettings.UsageObserver(s, slog.Default())
	source.Client.SetObserver(source.Observe)
	rt := sqltest.NewRuntime(s, inference.Config{}, nil, nil, nil, nil)
	catalog, err := prompt.Open(t.TempDir())
	sqltest.Require(t, err)
	catalog.Follow(func() prompt.Snapshot { return source.Catalogs.Load().Snapshot })
	rt.SetPromptCatalog(catalog)
	rt.SetAgents(func() assistant.Registry { return source.Catalogs.Load().Agents })
	rt.SetDefinitionResolver(func(ctx context.Context, snap prompt.Snapshot) (context.Context, assistant.Registry, error) {
		bound, defs, err := source.Resolve(ctx, snap)
		// The local fixture has no content or injection reviewer services.
		chat := defs["chat"]
		chat.Agent.ReviewInput = nil
		chat.Agent.ReviewOutput = nil
		defs["chat"] = chat
		return bound, defs, err
	})
	bound, err := rt.ImageObservationContext(ctx)
	sqltest.Require(t, err)
	if source.ImageProtocol(bound) != "image_generation" {
		t.Fatal("no pinned image route")
	}
	_, err = source.GenerateImage(bound, media.ImageRequest{Prompt: "fixture", Format: "png"})
	sqltest.Require(t, err)
	infer := assistant.ImageObservation(roles.Entry(builtin.NewRunner(builtin.Deps{LLM: source.Client, Models: source.Client})), source.Catalogs.Load().Routes.Config.AcceptsModelImages, "avatar")
	q := observation.Task{Prompt: "internal", Input: []agent.Item{agent.Text("user", "fixture")}}
	reply, err := infer(bound, false, q)
	sqltest.Require(t, err)
	if reply != "ok" {
		t.Fatal(reply)
	}
	q.Input[0].Images = []media.ModelImage{{}}
	if _, err = infer(bound, false, q); err == nil {
		t.Fatal("nonvisual compiler accepted an image")
	}
	var text, images, tokens int
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT sum(CASE WHEN provider_id='text' THEN call_count ELSE 0 END),
 sum(CASE WHEN provider_id='pictures' AND model_id='still' THEN call_count ELSE 0 END),sum(input_token_count+output_token_count)
 FROM model_usage_hours`).Scan(&text, &images, &tokens))
	if text != 1 || images != 1 || tokens != 15 {
		t.Fatal(text, images, tokens)
	}
}
