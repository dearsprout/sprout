package http

import (
	"bytes"
	"encoding/json"
	"fmt"
	"github.com/dearsprout/sprout/internal/adapters/connector"
	permissions "github.com/dearsprout/sprout/internal/security/review/permission"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
)

const methodPermissionConnectorPath = "/api/v1/connectors/permission-fixture"
const methodPermissionTestPath = methodPermissionConnectorPath + "/permissions"

func TestConnectorMethodPermissionsRoundTrip(t *testing.T) {
	fixture, settings := newMethodPermissionFixture(t)
	api := methodPermissionServer(t, settings)
	assertMethodPermissionActions(t, api, true)
	initial := methodPermissionRead(t, api)
	assertMethodPermissionMode(t, initial, "ask", "default")

	ordinary := initial.method(t, "records.write")
	if ordinary.Restricted || !slices.Equal(ordinary.ModeOptions, []string{"ask", "deny"}) || !initial.method(t, "records.share").Restricted {
		t.Fatalf("unexpected method options or restriction: %+v", initial.Sections)
	}
	methodPermissionHTTP(t, api, http.MethodPatch, methodPermissionTestPath, methodPermissionChange(initial, "records.write", "allow"), http.StatusForbidden, nil)
	methodPermissionHTTP(t, api, http.MethodPatch, methodPermissionTestPath, methodPermissionChange(initial, "records.share", "deny"), http.StatusForbidden, nil)
	if fixture.patches.Load() != 0 || fixture.resets.Load() != 0 {
		t.Fatal("rejected methods reached Sentinel")
	}

	readsBefore := fixture.reads.Load()
	var changed methodPermissionView
	methodPermissionHTTP(t, api, http.MethodPatch, methodPermissionTestPath, methodPermissionChange(initial, "records.write", "deny"), http.StatusOK, &changed)
	assertMethodPermissionMode(t, changed, "deny", "user_override")
	if bytes.Equal(initial.Revision, changed.Revision) || fixture.reads.Load() < readsBefore+2 || fixture.patches.Load() != 1 {
		t.Fatal("PATCH did not check and read back the change through daemon exactly once at Sentinel")
	}
	methodPermissionHTTP(t, api, http.MethodPatch, methodPermissionTestPath, methodPermissionChange(initial, "records.write", "ask"), http.StatusConflict, nil)
	methodPermissionHTTP(t, api, http.MethodDelete, methodPermissionTestPath, methodPermissionReset(initial), http.StatusConflict, nil)
	if fixture.patches.Load() != 1 || fixture.resets.Load() != 0 {
		t.Fatal("stale revisions reached Sentinel")
	}

	readsBefore = fixture.reads.Load()
	var reset methodPermissionView
	methodPermissionHTTP(t, api, http.MethodDelete, methodPermissionTestPath, methodPermissionReset(changed), http.StatusOK, &reset)
	assertMethodPermissionMode(t, reset, "ask", "default")
	if bytes.Equal(changed.Revision, reset.Revision) || fixture.reads.Load() < readsBefore+2 || fixture.resets.Load() != 1 {
		t.Fatal("DELETE did not check and read back the reset through daemon exactly once at Sentinel")
	}

	// The remote write succeeded, but its response cannot confirm the result.
	fixture.corruptReceipt.Store(true)
	methodPermissionHTTP(t, api, http.MethodPatch, methodPermissionTestPath, methodPermissionChange(reset, "records.write", "deny"), http.StatusServiceUnavailable, nil)
	if fixture.patches.Load() != 2 || fixture.resets.Load() != 1 {
		t.Fatal("an uncertain Sentinel response retried or undid the write")
	}
	assertMethodPermissionMode(t, methodPermissionRead(t, api), "deny", "user_override")
	if fixture.patches.Load() != 2 || fixture.resets.Load() != 1 {
		t.Fatal("reading the remote result attempted another write")
	}
}

func TestConnectorMethodPermissionsWithoutSentinelAreReadOnly(t *testing.T) {
	fixture, settings := newMethodPermissionFixture(t)
	settings.SentinelOrigin, settings.SentinelToken = "", ""
	api := methodPermissionServer(t, settings)
	assertMethodPermissionActions(t, api, false)
	initial := methodPermissionRead(t, api)
	assertMethodPermissionMode(t, initial, "ask", "default")
	methodPermissionHTTP(t, api, http.MethodPatch, methodPermissionTestPath, methodPermissionChange(initial, "records.write", "deny"), http.StatusForbidden, nil)
	methodPermissionHTTP(t, api, http.MethodDelete, methodPermissionTestPath, methodPermissionReset(initial), http.StatusForbidden, nil)
	assertMethodPermissionMode(t, methodPermissionRead(t, api), "ask", "default")
	if fixture.patches.Load() != 0 || fixture.resets.Load() != 0 {
		t.Fatal("read-only connector mutated the upstream policy")
	}
}

func TestConnectorPermissionInventoryReflectsConfirmedOverrides(t *testing.T) {
	fixture, settings := newMethodPermissionFixture(t)
	catalog, err := connector.LoadCatalog(settings)
	if err != nil {
		t.Fatal(err)
	}
	const topPath = "/api/v1/permissions"
	const categoryPath = topPath + "/connectors"
	websites := permissions.Group{Category: permissions.Websites, ItemCount: 2, PermissionCount: 1, Available: true, Editable: true}
	store := &permissionFixture{groups: []permissions.Group{{Category: permissions.Connectors}, websites}}
	api := httptest.NewServer(newTestServer(store, Config{Connectors: catalog}))
	t.Cleanup(api.Close)
	check := func(wantItems, wantOverrides int) {
		t.Helper()
		var summary permissions.Snapshot
		methodPermissionHTTP(t, api, http.MethodGet, topPath, "", http.StatusOK, &summary)
		var inventory permissions.Inventory
		methodPermissionHTTP(t, api, http.MethodGet, categoryPath, "", http.StatusOK, &inventory)
		if len(summary.Groups) != 2 || summary.Groups[1] != websites || summary.Groups[0] != inventory.Group ||
			!inventory.Available || inventory.ItemCount != wantItems || inventory.PermissionCount != wantOverrides ||
			len(inventory.Entries) != wantItems || inventory.Editable != (wantItems > 0) {
			t.Fatalf("unexpected summary or inventory: %+v / %+v", summary, inventory)
		}
		if wantItems > 0 && (inventory.Entries[0].ID != "permission-fixture" || inventory.Entries[0].Title != "Permission fixture") {
			t.Fatalf("missing real method owner: %+v", inventory.Entries)
		}
	}

	check(1, 0)
	current := methodPermissionRead(t, api)
	var changed methodPermissionView
	methodPermissionHTTP(t, api, http.MethodPatch, methodPermissionTestPath, methodPermissionChange(current, "records.write", "deny"), http.StatusOK, &changed)
	check(1, 1)

	// The general Sprout reset has no authority over the separately managed Sentinel rules.
	methodPermissionHTTP(t, api, http.MethodPost, topPath+"/reset", `{"revision":3}`, http.StatusNoContent, nil)
	check(1, 1)
	if fixture.resets.Load() != 0 {
		t.Fatal("local defaults reset touched Sentinel")
	}

	fixture.disconnected.Store(true)
	check(0, 0)
	fixture.disconnected.Store(false)
	check(1, 1)
	methodPermissionHTTP(t, api, http.MethodDelete, methodPermissionTestPath, methodPermissionReset(changed), http.StatusOK, nil)
	check(1, 0)

	fixture.readUnavailable.Store(true)
	var partial permissions.Snapshot
	methodPermissionHTTP(t, api, http.MethodGet, topPath, "", http.StatusOK, &partial)
	if len(partial.Groups) != 2 || partial.Groups[0].Available ||
		partial.Groups[0].Reason != connectorPermissionsUnavailable || partial.Groups[1] != websites {
		t.Fatalf("connector failure was not isolated: %+v", partial)
	}
	methodPermissionHTTP(t, api, http.MethodGet, categoryPath, "", http.StatusServiceUnavailable, nil)
	fixture.readUnavailable.Store(false)
	check(1, 0)

	readOnlySettings := settings
	readOnlySettings.SentinelOrigin, readOnlySettings.SentinelToken = "", ""
	readOnlyCatalog, err := connector.LoadCatalog(readOnlySettings)
	if err != nil {
		t.Fatal(err)
	}
	readOnly := httptest.NewServer(newTestServer(store, Config{Connectors: readOnlyCatalog}))
	t.Cleanup(readOnly.Close)
	var readOnlyInventory permissions.Inventory
	methodPermissionHTTP(t, readOnly, http.MethodGet, categoryPath, "", http.StatusOK, &readOnlyInventory)
	if !readOnlyInventory.Available || readOnlyInventory.Editable || len(readOnlyInventory.Entries) != 1 {
		t.Fatalf("unexpected read-only service state: %+v", readOnlyInventory)
	}

	empty := httptest.NewServer(newTestServer(store, Config{}))
	t.Cleanup(empty.Close)
	var unconfigured permissions.Inventory
	methodPermissionHTTP(t, empty, http.MethodGet, categoryPath, "", http.StatusOK, &unconfigured)
	if unconfigured.Available || unconfigured.Reason != "no_registered_executor" || len(unconfigured.Entries) != 0 {
		t.Fatalf("unexpected empty service state: %+v", unconfigured)
	}
}

type methodPermissionFixture struct {
	reads           atomic.Int32
	patches         atomic.Int32
	resets          atomic.Int32
	denied          atomic.Bool
	corruptReceipt  atomic.Bool
	disconnected    atomic.Bool
	readUnavailable atomic.Bool
}

func newMethodPermissionFixture(t *testing.T) (*methodPermissionFixture, connector.Settings) {
	t.Helper()
	const daemonToken = "method-fixture-daemon"
	const sentinelToken = "method-fixture-sentinel"
	fixture := &methodPermissionFixture{}
	daemon := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+daemonToken || r.Method != http.MethodGet || r.URL.RawQuery != "" {
			t.Errorf("unexpected daemon request: %s %s", r.Method, r.URL.Path)
			http.Error(w, "unexpected daemon request", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/connectors":
			state := "connected"
			if fixture.disconnected.Load() {
				state = "disconnected"
			}
			fmt.Fprintf(w, `{"ok":true,"result":{"connectors":[{"id":"permission-fixture","state":%q}]}}`, state)
		case "/api/connectors/permission-fixture/permissions":
			fixture.reads.Add(1)
			if fixture.readUnavailable.Load() {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			mode, source := "ask", "default"
			if fixture.denied.Load() {
				mode, source = "deny", "user_override"
			}
			fmt.Fprintf(w, `{"ok":true,"result":{"sections":[{"label":"Actions","groups":[{"label":"Records","methods":[
				{"key":"records.write","label":"Write record","mode":%q,"mode_options":["ask","deny"],"mode_source":%q},
				{"key":"records.share","label":"Share record","mode":"ask","mode_options":["ask","deny"],"mode_source":"default","restricted":true}
			]}]}]}}`, mode, source)
		default:
			t.Errorf("unexpected daemon path: %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(daemon.Close)
	sentinel := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+sentinelToken || r.URL.Path != "/permissions/connectors/permission-fixture" || r.URL.RawQuery != "" {
			t.Errorf("unexpected Sentinel request: %s %s", r.Method, r.URL.Path)
			http.Error(w, "unexpected Sentinel request", http.StatusBadRequest)
			return
		}
		switch r.Method {
		case http.MethodPatch:
			fixture.patches.Add(1)
			var input struct {
				Connector string            `json:"connector"`
				Methods   map[string]string `json:"methods"`
				Actor     string            `json:"actor"`
			}
			decoder := json.NewDecoder(r.Body)
			decoder.DisallowUnknownFields()
			if err := decoder.Decode(&input); err != nil || input.Connector != "permission-fixture" || input.Actor != "ui" ||
				len(input.Methods) != 1 || input.Methods["records.write"] != "deny" {
				t.Errorf("unexpected Sentinel PATCH body: %+v, %v", input, err)
				http.Error(w, "unexpected body", http.StatusBadRequest)
				return
			}
			fixture.denied.Store(true)
		case http.MethodDelete:
			fixture.resets.Add(1)
			data, err := io.ReadAll(r.Body)
			if err != nil || len(data) != 0 {
				t.Error("Sentinel DELETE must have an empty body")
				http.Error(w, "unexpected body", http.StatusBadRequest)
				return
			}
			fixture.denied.Store(false)
		default:
			t.Errorf("unexpected Sentinel method: %s", r.Method)
			http.Error(w, "unexpected method", http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if fixture.corruptReceipt.Load() {
			fmt.Fprint(w, `{"ok":`)
			return
		}
		if r.Method == http.MethodDelete {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		fmt.Fprint(w, `{"ok":true,"result":{"permissions":{}}}`)
	}))
	t.Cleanup(sentinel.Close)

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "connector.yaml"), []byte(`id: permission-fixture
title: Permission fixture
description: Isolated connector permission fixture
require_auth: true
`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "manifest.yaml"), []byte(`version: 1
connector: permission-fixture
actions:
  write:
    default: ask
    label: Records
    methods:
      records.write:
        label: Write record
      records.share:
        label: Share record
`), 0600); err != nil {
		t.Fatal(err)
	}
	return fixture, connector.Settings{
		Directory: dir, Origin: daemon.URL, Token: daemonToken, SentinelOrigin: sentinel.URL, SentinelToken: sentinelToken,
	}
}

func methodPermissionServer(t *testing.T, settings connector.Settings) *httptest.Server {
	t.Helper()
	catalog, err := connector.LoadCatalog(settings)
	if err != nil {
		t.Fatal(err)
	}
	api := httptest.NewServer(newTestServer(&stubStore{}, Config{Connectors: catalog}))
	t.Cleanup(api.Close)
	return api
}

type methodPermissionView struct {
	Revision json.RawMessage `json:"revision"`
	Sections []struct {
		Groups []struct {
			Methods []methodPermissionTestRow `json:"methods"`
		} `json:"groups"`
	} `json:"sections"`
}

type methodPermissionTestRow struct {
	Key         string   `json:"key"`
	Mode        string   `json:"mode"`
	ModeOptions []string `json:"modeOptions"`
	ModeSource  string   `json:"modeSource"`
	Restricted  bool     `json:"restricted"`
}

func (v methodPermissionView) method(t *testing.T, key string) methodPermissionTestRow {
	t.Helper()
	for _, section := range v.Sections {
		for _, group := range section.Groups {
			for _, method := range group.Methods {
				if method.Key == key {
					return method
				}
			}
		}
	}
	t.Fatalf("method %s missing from permission list: %+v", key, v)
	return methodPermissionTestRow{}
}

func methodPermissionRead(t *testing.T, api *httptest.Server) methodPermissionView {
	t.Helper()
	var view methodPermissionView
	methodPermissionHTTP(t, api, http.MethodGet, methodPermissionTestPath, "", http.StatusOK, &view)
	return view
}

func methodPermissionChange(v methodPermissionView, key, mode string) string {
	return fmt.Sprintf(`{"methodId":%q,"mode":%q,"revision":%s}`, key, mode, v.Revision)
}

func methodPermissionReset(v methodPermissionView) string {
	return fmt.Sprintf(`{"revision":%s}`, v.Revision)
}

func assertMethodPermissionMode(t *testing.T, view methodPermissionView, mode, source string) {
	t.Helper()
	if len(view.Revision) == 0 || string(view.Revision) == "null" || string(view.Revision) == `""` {
		t.Fatal("permission revision is missing")
	}
	row := view.method(t, "records.write")
	if row.Mode != mode || row.ModeSource != source {
		t.Fatalf("mode/source = %s/%s, want %s/%s", row.Mode, row.ModeSource, mode, source)
	}
}

func assertMethodPermissionActions(t *testing.T, api *httptest.Server, writable bool) {
	t.Helper()
	var entry struct {
		AllowedActions []string `json:"allowedActions"`
	}
	methodPermissionHTTP(t, api, http.MethodGet, methodPermissionConnectorPath, "", http.StatusOK, &entry)
	if !slices.Contains(entry.AllowedActions, "method_permissions") || slices.Contains(entry.AllowedActions, "edit_method_permissions") != writable {
		t.Fatalf("unexpected connector actions: %v, writable=%v", entry.AllowedActions, writable)
	}
}

func methodPermissionHTTP(t *testing.T, api *httptest.Server, method, path, body string, status int, result any) {
	t.Helper()
	request, err := http.NewRequestWithContext(t.Context(), method, api.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if body != "" {
		request.Header.Set("Content-Type", "application/json")
	}
	response, err := api.Client().Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	data, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != status {
		t.Fatalf("%s %s = %d, want %d: %s", method, path, response.StatusCode, status, data)
	}
	if result != nil {
		if err := json.Unmarshal(data, result); err != nil {
			t.Fatal(err)
		}
	}
}
