package settings

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/bootstrap/testdata/runtimetest"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	"github.com/dearsprout/sprout/internal/features/modelsettings"
	data "github.com/dearsprout/sprout/internal/features/modelsettings/contract"
	"github.com/dearsprout/sprout/internal/runtime/engine/external"
	server "github.com/dearsprout/sprout/internal/transport/http"
)

func TestMain(m *testing.M) { runtimetest.Main(m) }

type inspectDriver struct {
	external.ManagedDriver
	status  external.Status
	failure error
}

func (d inspectDriver) Inspect(context.Context, bool) (external.Status, error) {
	return d.status, d.failure
}

const modelsPath = "/api/v1/models"

func TestRuntimeDirectoryHTTP(t *testing.T) {
	source, svc, _ := testModelSettings(t, "version: 1\n")
	db, ctx := sqltest.Database(t)
	h := server.New(db, server.Config{ModelSettings: svc})
	routes := source.Catalogs.Load().Routes
	if len(routes.Settings.RuntimeSources) != 3 || len(routes.Config.Runtimes) != 0 {
		t.Fatal("default catalog")
	}
	var calls atomic.Int32
	var mode atomic.Int32
	started := make(chan struct{}, 3)
	release := make(chan struct{})
	for _, d := range routes.Settings.RuntimeSources {
		d.Inspect = func(ctx context.Context, model string, withQuota bool) modelsettings.Runtime {
			calls.Add(1)
			if _, ok := ctx.Deadline(); !ok || !withQuota || model != "" {
				t.Error("unbounded or wrong discovery")
			}
			drv := inspectDriver{}
			switch mode.Load() {
			case 0:
				started <- struct{}{}
				select {
				case <-release:
				case <-ctx.Done():
					t.Error("serial probes")
				}
				drv.failure = external.NotInstalled
			case 1:
				drv.status = external.Status{Path: "/Users/private/path", Version: "1.2.3"}
			default:
				drv.status = external.Status{Version: "2.0", Path: "/Users/private/path", LoggedIn: true, Models: []external.Model{
					{ID: "ok", Name: "primary", Efforts: []string{"low"}, ImageInput: true}, {ID: "second", Name: "private@example.com"},
					{ID: "invalid@example.com"}, {ID: "sk-very-private-token"}, {ID: "fixed", Efforts: []string{}},
				}, Limits: &external.RateLimits{Primary: &external.Window{UsedPercent: 13, WindowDurationMins: 300, ResetsAt: 2000000000}}}
				if mode.Load() == 3 && d.Type == "qoder" {
					drv = inspectDriver{failure: context.DeadlineExceeded}
				}
				if mode.Load() == 3 && d.Type == "antigravity" {
					drv = inspectDriver{failure: errors.New("private@example.com token=confidential")}
				}
			}
			return inspectRuntime(ctx, drv, "", true)
		}
	}
	sqltest.SettingsRequest(t, h, "GET", modelsPath+"/settings", "", 200)
	if calls.Load() != 0 {
		t.Fatal("legacy GET launched a CLI")
	}
	var wg sync.WaitGroup
	wg.Go(func() {
		for range 3 {
			select {
			case <-started:
			case <-time.After(3 * time.Second):
				t.Error("probes did not run in parallel")
				close(release)
				return
			}
		}
		close(release)
	})
	read := func(refresh bool) []modelsettings.Runtime {
		t.Helper()
		method, path := "GET", modelsPath+"/settings"
		if refresh {
			method, path = "POST", modelsPath+"/refresh"
		}
		raw := sqltest.SettingsRequest(t, h, method, path+"?runtimes=1", "", 200)
		for _, s := range []string{"private", "@example", "confidential", "/Users", "token="} {
			if strings.Contains(raw, s) {
				t.Fatal("leaked discovery data")
			}
		}
		var snap modelsettings.Snapshot
		sqltest.Require(t, json.Unmarshal([]byte(raw), &snap))
		if len(snap.Runtimes) != 4 || len(snap.Assignments) != 7 || snap.Runtimes[0].Name != "builtin" || len(snap.Runtimes[0].Roles) != 7 {
			t.Fatal("incomplete runtime projection")
		}
		return snap.Runtimes[1:]
	}
	for i, r := range read(false) {
		if r.Type != []string{"codex", "qoder", "antigravity"}[i] || r.Name != r.Type || r.Status != "not_installed" || r.Installed {
			t.Error(r)
		}
	}
	wg.Wait()
	mode.Store(1)
	read(false)
	if calls.Load() != 3 {
		t.Fatal("cache miss")
	}
	for _, r := range read(true) {
		if !r.Installed || r.LoggedIn || r.Status != "not_logged_in" || r.Version != "1.2.3" {
			t.Error(r)
		}
	}
	mode.Store(2)
	for _, r := range read(true) {
		if !r.LoggedIn || r.Status != "ready" || len(r.Models) != 3 || !r.Models[0].ImageInput || r.Models[1].Thinking != nil || r.Models[2].Thinking == nil || len(r.Windows) != 1 || r.Windows[0].ResetsAt.Unix() != 2000000000 {
			t.Fatal("catalog, quota or effort state lost")
		}
	}
	mode.Store(3)
	got := read(true)
	if got[0].Status != "ready" || got[1].Status != "probe_timeout" || got[2].Status != "probe_failed" || calls.Load() != 12 {
		t.Fatal(got)
	}
	if _, err := svc.RuntimeModel(ctx, "absent", "second"); err == nil {
		t.Fatal("unknown runtime")
	}
}

func TestRuntimeAssignmentHTTP(t *testing.T) {
	bin := runtimetest.ACPFixture(t)
	raw := strings.Replace(providersFixture, "https://example.org/v1", "http://127.0.0.1:1/v1", 1) + "runtimes:\n  custom: {type: qoder, path: " + bin + "}\n  codex: {type: codex, path: /missing/codex}\n  agy: {type: antigravity, path: /missing/agy}\n"
	source, svc, path := testModelSettings(t, raw)
	db, ctx := sqltest.Database(t)
	h := server.New(db, server.Config{ModelSettings: svc})
	rev := source.Current().Revision
	call := func(method, suffix, body string, status int) string {
		t.Helper()
		resp := sqltest.SettingsRequest(t, h, method, modelsPath+suffix, body, status)
		if strings.Contains(resp, bin) || strings.Contains(resp, "file-key") || strings.Contains(resp, "@example.com") {
			t.Fatal("private data in response")
		}
		return resp
	}
	patch := func(name, assignment string, status int, want string) modelsettings.Snapshot {
		t.Helper()
		resp := call("PATCH", "/roles/"+name, fmt.Sprintf(`{"revision":%d,"assignment":%s}`, rev, assignment), status)
		if status != 200 {
			if !strings.Contains(resp, `"code":"`+want+`"`) {
				t.Fatal(resp)
			}
			if rev != source.Current().Revision {
				t.Fatal("failure published")
			}
			return modelsettings.Snapshot{}
		}
		var snap modelsettings.Snapshot
		sqltest.Require(t, json.Unmarshal([]byte(resp), &snap))
		rev = snap.Revision
		return snap
	}
	call("GET", "/settings?runtimes=1", "", 200)
	model := call("GET", "/runtimes/custom?modelId=second", "", 200)
	if !strings.Contains(model, `"thinking":["high"]`) {
		t.Fatal(model)
	}
	patch("main", `{"runtime":"codex","modelId":"unknown"}`, 422, "not_installed")
	patch("main", `{"runtime":"custom","modelId":"unknown"}`, 400, "model_not_found")
	patch("main", `{"runtime":"custom","modelId":"second","thinking":"low"}`, 400, "thinking_unsupported")
	patch("main", `{"runtime":"builtin","providerId":"text","modelId":"flash","thinking":"low"}`, 400, "thinking_unsupported")
	call("PATCH", "/roles/main", fmt.Sprintf(`{"revision":%d,"assignment":{"runtime":"builtin","modelId":"text/unlisted"}}`, rev), 400)
	b, err := os.ReadFile(path)
	if err != nil || string(b) != raw {
		t.Fatal("failed save changed YAML")
	}
	snap := patch("main", `{"runtime":"custom","modelId":"primary","thinking":"low"}`, 200, "")
	if snap.Roles[0].ModelID != "flash" || snap.Assignments[1].InheritedFrom != "main" || snap.Assignments[2].InheritedFrom != "background" || len(snap.Assignments) != 7 {
		t.Fatal(snap.Assignments)
	}
	before := source.Catalogs.Load()
	snap = patch("background", `{"modelId":"second","thinking":"high"}`, 200, "")
	if snap.Assignments[2].Effective.ModelID != "second" || snap.Assignments[3].Effective.Thinking != "high" || snap.Assignments[4].Effective.ModelID != "primary" {
		t.Fatal(snap.Assignments)
	}
	_, old, err := source.Resolve(ctx, before.Snapshot)
	sqltest.Require(t, err)
	if old["feed"].Agent.Model.Ref != "primary" || source.Catalogs.Load().Agents["feed"].Agent.Model.Ref != "second" {
		t.Fatal("changed accepted work")
	}
	patch("feed", `{"runtime":"builtin","providerId":"text","modelId":"flash","thinking":"disabled"}`, 200, "")
	snap = patch("feed", `{}`, 200, "")
	if snap.Assignments[2].Explicit != (data.Selection{}) || snap.Assignments[2].Effective.Runtime != "custom" {
		t.Fatal("did not inherit")
	}
	patch("background", `{}`, 200, "")
	sqltest.Require(t, os.WriteFile(bin+".signed-out", nil, 0600))
	patch("main", `{"runtime":"custom","modelId":"primary"}`, 422, "not_logged_in")
	if resp := call("GET", "/settings?runtimes=1", "", 200); !strings.Contains(resp, `"status":"not_logged_in"`) {
		t.Fatal("logout not visible")
	}
	snap = patch("main", `{"runtime":"builtin"}`, 200, "")
	if snap.Assignments[0].Effective.ProviderID != "text" || source.Catalogs.Load().Agents["chat"].Agent.Model.Ref != "text/flash" || source.Catalogs.Load().Routes.Config.Runtimes["custom"].Path != bin {
		t.Fatal("switch back or pinned cleanup driver")
	}
	if entries, _ := filepath.Glob(filepath.Join(filepath.Dir(path), ".model-*.yaml")); len(entries) > 0 {
		t.Fatal("temp file left behind")
	}
}

func TestRuntimeFirstRegistrationAndConflict(t *testing.T) {
	source, svc, path := testModelSettings(t, "# untouched\nversion: 1\n")
	db, _ := sqltest.Database(t)
	h := server.New(db, server.Config{ModelSettings: svc})
	d := source.Current().RuntimeSources[0]
	d.Inspect = func(context.Context, string, bool) modelsettings.Runtime {
		return modelsettings.Runtime{Status: "ready", Models: []modelsettings.RuntimeModel{{ID: "first", Thinking: []string{"low"}}}}
	}
	body := fmt.Sprintf(`{"revision":%d,"assignment":{"runtime":"codex","modelId":"first","thinking":"low"}}`, source.Current().Revision)
	var statuses [2]int
	var wg sync.WaitGroup
	for i := range statuses {
		wg.Go(func() {
			req := httptest.NewRequest("PATCH", "http://localhost"+modelsPath+"/roles/main", strings.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			h.ServeHTTP(w, req)
			statuses[i] = w.Code
		})
	}
	wg.Wait()
	slices.Sort(statuses[:])
	b, err := os.ReadFile(path)
	if err != nil || statuses != [2]int{200, 409} || !strings.HasPrefix(string(b), "# untouched\n") || source.Catalogs.Load().Routes.Config.Runtimes["codex"].Type != "codex" || !slices.Equal(svc.TextModels(), []string{"first"}) {
		t.Fatal(statuses, err)
	}
	if _, err := svc.Assign(t.Context(), source.Current().Revision, data.Main, data.Selection{Runtime: "builtin"}); !errors.Is(err, data.BuiltinUnavailable) {
		t.Fatal("missing text connection", err)
	}
}

func TestApprovalConfiguration(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, "config.yaml")
	for _, tc := range []struct {
		routes, security string
		ok               bool
	}{
		{externalFixture, "approval: {model: {enabled: true}}", true},
		{externalFixture, "approval: {model: {enabled: false}}", true},
		{externalFixture, "approval: {model: {enabled: true, provider: missing}}", false},
		{externalFixture, "approval: {voice: {enabled: true}}", false},
		{externalFixture, "content_safety: {enabled: true}", false},
		{providersFixture, "approval: {model: {enabled: true}}", true},
		{providersFixture, "approval: {model: {provider: text, model: checker}}", true},
		{providersFixture, "approval: {model: {model: orphan}}", false},
		{providersFixture, "approval: {model: {thinking: disabled}}", false},
		{providersFixture, "approval: {model: {provider: text}}", false},
		{mixedFixture + "  browser: {runtime: builtin}\n", "approval: {model: {enabled: true}}", true},
	} {
		sqltest.Require(t, os.WriteFile(path, []byte(tc.routes+"security: {"+tc.security+"}\n"), 0600))
		cfg, err := Load(home, path, map[string]string{"SPROUT_ROLES": "", "SPROUT_MODEL_PROVIDERS": "", "SPROUT_SECURITY": ""})
		if (err == nil) != tc.ok {
			t.Fatal(tc.security, err)
		}
		if tc.ok && cfg.Security.Approval.Model.Enabled == strings.Contains(tc.security, "enabled: false") {
			t.Fatal("approval switch changed")
		}
	}
}

// Opt-in inspection is deliberately separate from CLI inference tests.
func TestLocalRuntimeCatalogOnly(t *testing.T) {
	if os.Getenv("SPROUT_RUNTIME_CATALOG_TEST") != "1" {
		t.Skip("requires local CLIs")
	}
	cfg := Options{}
	cfg.Home = t.TempDir()
	routes, err := BuildModelRoutes(cfg)
	sqltest.Require(t, err)
	for _, d := range routes.Settings.RuntimeSources {
		t.Run(d.Type, func(t *testing.T) {
			t.Parallel()
			r := d.Probe(t.Context(), "", false)
			t.Logf("status=%s version=%s loggedIn=%t models=%d", r.Status, r.Version, r.LoggedIn, len(r.Models))
			if r.Status == "ready" && len(r.Models) == 0 {
				t.Error("empty catalog")
			}
		})
	}
}
