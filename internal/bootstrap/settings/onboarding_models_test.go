package settings

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/dearsprout/sprout/internal/bootstrap/testdata/runtimetest"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	"github.com/dearsprout/sprout/internal/features/modelsettings"
	data "github.com/dearsprout/sprout/internal/features/modelsettings/contract"
	server "github.com/dearsprout/sprout/internal/transport/http"
)

func TestAccountPresets(t *testing.T) {
	for _, tc := range []struct {
		vendor           string
		ids, declared    []string
		main, background string
		roles            int
	}{
		{"bailian_token_plan", nil, nil, "qwen3.8-max", "qwen3.8-flash", 9},
		{"bailian", nil, nil, "qwen3.8-max", "qwen3.8-flash", 8},
		{"openai", nil, nil, "gpt-5.4", "gpt-5.4-mini", 7},
		{"minimax", nil, nil, "MiniMax-M4", "MiniMax-M3.1-Flash", 4},
		{"minimax", []string{"MiniMax-M3", "MiniMax-M3.1-Flash"}, nil, "MiniMax-M3.1-Flash", "MiniMax-M3.1-Flash", 4},
		{"custom", []string{"qwen-image-3.0-pro", "custom-1", "custom-2"}, nil, "custom-1", "custom-1", 4},
		{"custom", []string{"else"}, []string{"first", "second"}, "first", "first", 4},
		{"custom", nil, nil, "", "", 0},
	} {
		t.Run(tc.vendor, func(t *testing.T) {
			src, _, path := testModelSettings(t, "version: 1\n")
			svc := modelsettings.New(src, func(string, string) modelsettings.ListModels {
				return func(context.Context) ([]string, error) {
					if tc.ids == nil {
						return nil, errors.New("unreachable")
					}
					return tc.ids, nil
				}
			}, nil, nil)
			db, ctx := sqltest.Database(t)
			h := server.New(db, server.Config{ModelSettings: svc})
			body := map[string]any{"revision": src.Current().Revision, "vendorId": tc.vendor, "apiKey": "fixture-value"}
			if tc.vendor == "custom" {
				body["name"], body["baseUrl"], body["protocol"], body["apiKey"] = "local", "http://localhost:8888/v1", "responses", ""
				if tc.declared != nil {
					body["models"] = tc.declared
				}
			}
			req, _ := json.Marshal(body)
			var saved modelsettings.SavedAccount
			sqltest.Require(t, json.Unmarshal([]byte(sqltest.SettingsRequest(t, h, "POST", "/api/v1/models/accounts", string(req), 201)), &saved))
			snap, err := svc.Snapshot(ctx, false)
			sqltest.Require(t, err)
			raw, err := os.ReadFile(path)
			sqltest.Require(t, err)
			if !reflect.DeepEqual(saved.Settings, snap) || len(snap.Accounts) != 1 || len(snap.Accounts[0].Roles) != tc.roles || strings.Contains(string(raw), "\nmodel:") {
				t.Fatal("account or snapshot", snap)
			}
			for _, role := range snap.Roles[:4] {
				want := tc.background
				if role.ID == data.Main {
					want = tc.main
				}
				if role.ModelID != want || role.Available != (want != "") {
					t.Fatal(role)
				}
			}
			if tc.main != "" {
				second, err := svc.Create(ctx, snap.Revision, data.NewAccount{VendorID: "bailian", APIKey: "second-value"})
				sqltest.Require(t, err)
				for i, r := range snap.Roles {
					if r.Available && r != second.Settings.Roles[i] {
						t.Fatal("replaced", r)
					}
				}
			}
		})
	}
}

func TestOnboardingModelsHTTP(t *testing.T) {
	path := runtimetest.ACPFixture(t)
	src, svc, _ := testModelSettings(t, "version: 1\nruntimes: {qoder: {type: qoder, path: "+path+"}, codex: {type: codex, path: /absent/codex}, antigravity: {type: antigravity, path: /absent/agy}}\n")
	db, _ := sqltest.Database(t)
	h := server.New(db, server.Config{ModelSettings: svc})
	call := func(runtime string, rev int64, status int) string {
		return sqltest.SettingsRequest(t, h, "POST", "/api/v1/onboarding/models", fmt.Sprintf(`{"revision":%d,"runtime":%q}`, rev, runtime), status)
	}
	rev := src.Current().Revision
	call("builtin", rev, 400)
	if !strings.Contains(call("codex", rev, 422), "not_installed") {
		t.Fatal("missing runtime error")
	}
	var snap modelsettings.Snapshot
	sqltest.Require(t, json.Unmarshal([]byte(call("qoder", rev, 200)), &snap))
	if snap.Revision == rev || len(snap.Runtimes) != 4 || snap.Assignments[0].Effective.ModelID != "primary" || snap.Assignments[6].Explicit.Runtime != "" {
		t.Fatal(snap)
	}
	call("qoder", rev, 409)
	call("qoder", snap.Revision, 409)
}
