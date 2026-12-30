package settings

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dearsprout/sprout/internal/capabilities/web"
	"github.com/dearsprout/sprout/internal/config"
	"github.com/dearsprout/sprout/internal/registry"
)

func TestSearchFactoryResolvesOnlyNamedSecret(t *testing.T) {
	home := t.TempDir()
	t.Setenv("SPROUT_CONFIG", "")
	t.Setenv("SPROUT_SECRETS", "")
	if err := os.WriteFile(filepath.Join(home, "config.yaml"), []byte("version: 1\nsecrets:\n  news: private-fixture\n"), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.LoadConfigWithHome(home)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Mkdir(filepath.Join(home, "search-sources"), 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(home, "search-sources/tavily.yaml"), []byte("id: tavily\nengine: tavily\nverticals: [news]\nsecret: news\n"), 0600); err != nil {
		t.Fatal(err)
	}
	c, err := registry.Load([]registry.Level{{Name: "instance", FS: os.DirFS(home)}})
	if err != nil {
		t.Fatal(err)
	}
	defs := c.SearchSources()
	data, _ := json.Marshal(defs)
	if len(defs) != 1 || defs[0].Quota.Monthly != 1000 || strings.Contains(string(data), "private-fixture") {
		t.Fatal("invalid source definition")
	}
	deps := SearchDeps{Send: func(_ context.Context, req web.Request) ([]byte, error) {
		if req.Bearer != "private-fixture" || strings.Contains(req.URL+string(req.Body), req.Bearer) || !strings.Contains(string(req.Body), `"topic":"news"`) {
			t.Fatal("unexpected credential routing")
		}
		return []byte(`{"results":[]}`), nil
	}}
	if _, err = deps.build(defs, nil); err == nil {
		t.Fatal("missing secret accepted")
	}
	service, err := deps.build(defs, cfg.Secrets)
	if err != nil || !service.Available("news") {
		t.Fatal(err)
	}
	if _, err = service.Sources[0].Engine.Search(t.Context(), web.Query{Query: "public", Limit: 3, Verticals: []string{"news"}}); err != nil {
		t.Fatal(err)
	}
}
