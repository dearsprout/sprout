package http

import (
	recorderr "github.com/dearsprout/sprout/internal/shared/record"

	"context"
	"encoding/json"
	"errors"
	"github.com/dearsprout/sprout/internal/security/approval"
	permissions "github.com/dearsprout/sprout/internal/security/review/permission"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type permissionFixture struct {
	Store
	err      error
	groups   []permissions.Group
	category permissions.Category
	defaults permissions.DefaultsChange
	site     string
	rule     permissions.RuleChange
	reset    int64
	session  string
	before   string
	limit    int
	approval string
	decision permissions.Decision
}

func (f *permissionFixture) PermissionSnapshot(context.Context) (permissions.Snapshot, error) {
	return permissions.Snapshot{Revision: 3, Defaults: permissions.Defaults{Level: permissions.LevelAuto}, Groups: f.groups}, f.err
}

func (f *permissionFixture) PermissionInventory(_ context.Context, category permissions.Category) (permissions.Inventory, error) {
	f.category = category
	for _, group := range f.groups {
		if group.Category == category {
			return permissions.Inventory{Group: group, Revision: 3}, f.err
		}
	}
	return permissions.Inventory{Group: permissions.Group{Category: category}, Revision: 3}, f.err
}

func (f *permissionFixture) SetPermissionDefaults(_ context.Context, change permissions.DefaultsChange) error {
	f.defaults = change
	return f.err
}

func (f *permissionFixture) SetExecPermission(_ context.Context, change permissions.RuleChange) error {
	f.rule = change
	return f.err
}
func (f *permissionFixture) SetWebsitePermission(_ context.Context, site string, change permissions.RuleChange) error {
	f.site, f.rule = site, change
	return f.err
}

func (f *permissionFixture) ResetPermissionPolicy(_ context.Context, revision int64) error {
	f.reset = revision
	return f.err
}

func (f *permissionFixture) Approvals(_ context.Context, session, before string, limit int) (permissions.ApprovalList, error) {
	f.session, f.before, f.limit = session, before, limit
	return permissions.ApprovalList{}, f.err
}

func (f *permissionFixture) DecideApproval(_ context.Context, id string, decision permissions.Decision) (permissions.Approval, error) {
	f.approval, f.decision = id, decision
	if decision.SessionID != "owned" {
		return permissions.Approval{}, recorderr.ErrNotFound
	}
	return permissions.Approval{ID: id, SessionID: decision.SessionID, Status: permissions.Approved, Revision: 2}, f.err
}

func TestExecInventoryReflectsRegisteredHost(t *testing.T) {
	for _, ready := range []bool{false, true} {
		store := &permissionFixture{groups: []permissions.Group{
			{Category: permissions.Connectors},
			{Category: permissions.Exec, Available: true, Editable: true, ItemCount: 1},
		}}
		handler := http.NewServeMux()
		(&permissionsRoutes{permissions: approval.NewManagement(store, store, store, nil), execAvailable: ready}).registerPermissions(handler)
		for _, route := range []string{"/api/v1/permissions/exec", "/api/v1/permissions"} {
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, httptest.NewRequest("GET", route, nil))
			var body struct {
				permissions.Group
				Groups []permissions.Group `json:"groups"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			group := body.Group
			if route == "/api/v1/permissions" && len(body.Groups) == 2 {
				group = body.Groups[1]
			}
			if w.Code != http.StatusOK || group.Category != permissions.Exec || group.ItemCount != 1 ||
				group.Available != ready || group.Editable != ready || (!ready && group.Reason != "no_registered_executor") {
				t.Fatalf("%s, host ready=%t: %s", route, ready, w.Body.String())
			}
		}
	}
}

func TestPermissionRoutesValidateAndProject(t *testing.T) {
	store := &permissionFixture{}
	handler := http.NewServeMux()
	(&permissionsRoutes{permissions: approval.NewManagement(store, store, store, nil), browserGrants: approval.NewManagement(store, store, store, nil), httpCore: &httpCore{logger: slog.New(slog.NewTextHandler(io.Discard, nil))}}).registerPermissions(handler)
	call := func(method, route, input string, expected int) string {
		t.Helper()
		r := httptest.NewRequest(method, route, strings.NewReader(input))
		if input != "" {
			r.Header.Set("Content-Type", "application/json")
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != expected {
			t.Fatalf("%s %s status %d, want %d: %s", method, route, w.Code, expected, w.Body.String())
		}
		return w.Body.String()
	}
	if actual := call("GET", "/api/v1/permissions", "", 200); !strings.Contains(actual, `"groups":[]`) || !strings.Contains(actual, `"level":"auto"`) {
		t.Fatalf("empty snapshot: %s", actual)
	}
	if actual := call("GET", "/api/v1/permissions/tasks", "", 200); !strings.Contains(actual, `"entries":[]`) || store.category != permissions.Tasks {
		t.Fatalf("empty task inventory: %s", actual)
	}
	call("GET", "/api/v1/permissions/unknown", "", 404)
	call("GET", "/api/v1/permissions/exec", "", 200)
	call("PUT", "/api/v1/permissions/exec", `{"revision":3,"mode":"allow"}`, 400)
	call("PUT", "/api/v1/permissions/exec", `{"revision":3,"mode":"deny"}`, 204)
	if store.rule.Mode != permissions.Deny || store.rule.Revision != 3 {
		t.Fatal("exec permission", store.rule)
	}
	const defaults = "/api/v1/permissions/defaults"
	call("PATCH", defaults, `{"revision":3,"level":"full","onlyForThisTask":true}`, 400)
	if store.defaults.Revision != 0 {
		t.Fatal("unknown grant restriction was ignored")
	}
	for _, invalid := range []string{`""`, `null`, `"allow"`, `"FULL"`, `1`} {
		call("PATCH", defaults, `{"revision":3,"websites":"ask_always","level":`+invalid+`}`, 400)
	}
	call("PATCH", defaults, `{"revision":0,"level":"ask"}`, 400)
	call("PATCH", defaults, `{"revision":3,"level":"ask"}`, 204)
	if store.defaults.Level != permissions.LevelAsk {
		t.Fatal(store.defaults)
	}
	call("PATCH", defaults, `{"revision":3,"connectors":"ask_sensitive","websites":"ask_always","level":"full"}`, 204)
	if store.defaults.Level != permissions.LevelFull || store.defaults.Connectors != permissions.AskSensitive || store.defaults.Websites != permissions.AskAlways {
		t.Fatal(store.defaults)
	}
	store.err = recorderr.ErrConflict
	call("PATCH", defaults, `{"revision":3,"level":"auto"}`, 409)
	store.err = nil
	call("PATCH", "/api/v1/permissions/defaults", `{"revision":3,"websites":"allow"}`, 400)
	call("PATCH", "/api/v1/permissions/defaults", `{"revision":3,"websites":"ask_always"}`, 204)
	if store.defaults.Revision != 3 || store.defaults.Websites != permissions.AskAlways {
		t.Fatalf("default write: %+v", store.defaults)
	}
	call("PUT", "/api/v1/permissions/overrides/example", `{"revision":4,"mode":"default"}`, 204)
	if store.site != "example" || store.rule.Revision != 4 || store.rule.Mode != permissions.Default {
		t.Fatalf("website rule: %s %+v", store.site, store.rule)
	}
	call("PUT", "/api/v1/permissions/overrides/example", `{"revision":4,"defaultEnabled":false}`, 204)
	if store.rule.DefaultEnabled == nil || *store.rule.DefaultEnabled || store.rule.Mode != "" {
		t.Fatal("website preset toggle lost", store.rule)
	}
	call("PUT", "/api/v1/permissions/overrides/example", `{"revision":4,"defaultEnabled":false,"mode":"deny"}`, 400)
	call("POST", "/api/v1/permissions/reset", `{"revision":0}`, 400)
	call("POST", "/api/v1/permissions/reset", `{"revision":5}`, 204)
	if store.reset != 5 {
		t.Fatalf("reset revision: %d", store.reset)
	}
	if got := call("GET", "/api/v1/approvals", "", 200); !strings.Contains(got, `"pending":[],"recent":[]`) ||
		store.session != "" || store.limit != 30 {
		t.Fatalf("unfiltered approvals: %s", got)
	}
	call("GET", "/api/v1/approvals?sessionId=owned&cursor=opaque&limit=2", "", 200)
	if store.session != "owned" || store.before != "opaque" || store.limit != 2 {
		t.Fatal("approval query did not preserve scope and cursor")
	}
	for _, route := range []string{
		"/api/v1/approvals?sessionId=%", "/api/v1/approvals?sessionId=owned&sessionId=other",
		"/api/v1/approvals?sessionId=", "/api/v1/approvals?cursor=%00", "/api/v1/approvals?limit=101",
	} {
		call("GET", route, "", 400)
	}
	const decide = "/api/v1/approvals/example/decision"
	call("POST", decide, `{"revision":1,"decision":"allow_once"}`, 400)
	call("POST", decide, `{"sessionId":"owned","revision":1,"decision":"unsupported"}`, 400)
	call("POST", decide, `{"sessionId":"other","revision":1,"decision":"allow_once"}`, 404)
	if got := call("POST", decide, `{"sessionId":"owned","revision":1,"decision":"allow_once"}`, 200); !strings.Contains(got, `"allowedDecisions":[]`) ||
		store.approval != "example" || store.decision.SessionID != "owned" || store.decision.Revision != 1 {
		t.Fatalf("approval response: %s", got)
	}
	store.err = recorderr.ErrConflict
	call("POST", decide, `{"sessionId":"owned","revision":1,"decision":"deny"}`, 409)
	store.err = errors.New("private backing error detail")
	if got := call("GET", "/api/v1/permissions", "", 503); strings.Contains(got, "private backing") {
		t.Fatalf("permission error leaked internal detail: %s", got)
	}
}

func (f *permissionFixture) BrowserGrants(_ context.Context, session string) (permissions.BrowserGrantList, error) {
	f.session = session
	return permissions.BrowserGrantList{Revision: 3, Grants: []permissions.BrowserGrant{{ID: "grant", SessionID: session, WorkID: "work", Scope: "task_web", Origin: "*"}}}, f.err
}
func (f *permissionFixture) RevokeBrowserGrant(_ context.Context, session, id string, revision int64) error {
	f.session, f.approval, f.reset = session, id, revision
	if revision < 1 {
		return recorderr.ErrInvalid
	}
	return f.err
}
func TestBrowserGrantRoutes(t *testing.T) {
	store := &permissionFixture{}
	mux := http.NewServeMux()
	(&permissionsRoutes{permissions: approval.NewManagement(store, store, store, nil), browserGrants: approval.NewManagement(store, store, store, nil), httpCore: &httpCore{logger: slog.New(slog.NewTextHandler(io.Discard, nil))}}).registerPermissions(mux)
	for _, tt := range []struct {
		method, path, body string
		status             int
	}{
		{"GET", "/api/v1/permissions/browser-grants", "", 400},
		{"GET", "/api/v1/permissions/browser-grants?sessionId=owned", "", 200},
		{"DELETE", "/api/v1/permissions/browser-grants/grant", `{"sessionId":"owned","revision":0}`, 400},
		{"DELETE", "/api/v1/permissions/browser-grants/grant", `{"sessionId":"owned","revision":3}`, 204},
	} {
		r := httptest.NewRequest(tt.method, tt.path, strings.NewReader(tt.body))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		if w.Code != tt.status {
			t.Fatalf("%s %d: %s", tt.path, w.Code, w.Body.String())
		}
	}
	if store.session != "owned" || store.approval != "grant" || store.reset != 3 {
		t.Fatal("scope not forwarded")
	}
	store.err = recorderr.ErrConflict
	r := httptest.NewRequest("DELETE", "/api/v1/permissions/browser-grants/grant", strings.NewReader(`{"sessionId":"owned","revision":3}`))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, r)
	if w.Code != 409 {
		t.Fatal(w.Code)
	}
}

func (f *permissionFixture) GetApproval(context.Context, string, string) (permissions.Approval, error) {
	return permissions.Approval{}, f.err
}
func (f *permissionFixture) CancelPendingApproval(context.Context, string, string, int64) error {
	return f.err
}
