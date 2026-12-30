package http

import (
	connectorcontract "github.com/dearsprout/sprout/internal/capabilities/connector"

	"context"
	"encoding/json"
	"errors"
	"github.com/dearsprout/sprout/internal/adapters/connector"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

const connectorsPath = "/api/v1/connectors"

func connectorRequest(t *testing.T, api http.Handler, path string, code int) *httptest.ResponseRecorder {
	t.Helper()
	response := httptest.NewRecorder()
	api.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "http://localhost"+path, nil))
	if response.Code != code {
		t.Fatalf("%s: status %d, want %d: %s", path, response.Code, code, response.Body)
	}
	return response
}

func connectorJSON[T any](t *testing.T, api http.Handler, path string) T {
	t.Helper()
	response := connectorRequest(t, api, path, http.StatusOK)
	var value T
	if err := json.Unmarshal(response.Body.Bytes(), &value); err != nil {
		t.Fatalf("%s: decode response: %v", path, err)
	}
	return value
}

func connectorAPI(t *testing.T, registrations ...connector.Registration) http.Handler {
	t.Helper()
	catalog, err := connector.New(registrations...)
	if err != nil {
		t.Fatal(err)
	}
	return newTestServer(&stubStore{}, Config{Connectors: catalog})
}

func connectorFixture(id string, status connector.Status) connector.Registration {
	return connector.Registration{
		Definition: connectorcontract.Definition{
			ID: id, Name: "Test " + id, Description: "A test connection",
			ManagementKind: connectorcontract.Auth,
		},
		Status: func(context.Context) (connector.Status, error) { return status, nil },
	}
}

type testConnectorCatalogRow struct {
	ID                       string   `json:"id"`
	Name                     string   `json:"name"`
	Description              string   `json:"description"`
	State                    string   `json:"state"`
	ManagementKind           string   `json:"managementKind"`
	Available                bool     `json:"available"`
	NeedsReauth              bool     `json:"needsReauth"`
	SupportsMultipleAccounts bool     `json:"supportsMultipleAccounts"`
	AllowedActions           []string `json:"allowedActions"`
}

func TestConnectorCatalogStates(t *testing.T) {
	empty := connectorJSON[[]testConnectorCatalogRow](t, newTestServer(&stubStore{}, Config{}), connectorsPath)
	if empty == nil || len(empty) != 0 {
		t.Fatalf("default directory = %#v, want an empty JSON array", empty)
	}

	linked := connectorFixture("calendar", connector.Status{
		Available: true,
		Accounts: []connectorcontract.LinkedAccount{
			{Account: connectorcontract.Account{ID: "account-one", Name: "Work", IsDefault: true, NeedsReauth: true}},
		},
	})
	linked.Definition.SupportsMultipleAccounts = true
	policy := connectorFixture("policy", connector.Status{Available: true})
	policy.Definition.ManagementKind = connectorcontract.PolicyOnly
	api := connectorAPI(t, linked, policy,
		connectorFixture("storage", connector.Status{Available: true}),
		connectorFixture("future", connector.Status{ComingSoon: true}),
		connectorFixture("disabled", connector.Status{}),
	)

	want := map[string]testConnectorCatalogRow{
		"calendar": {State: "connected", ManagementKind: "auth", Available: true, NeedsReauth: true, SupportsMultipleAccounts: true},
		"disabled": {State: "disconnected", ManagementKind: "auth"},
		"future":   {State: "coming_soon", ManagementKind: "auth"},
		"policy":   {State: "connected", ManagementKind: "policy_only", Available: true},
		"storage":  {State: "disconnected", ManagementKind: "auth", Available: true},
	}
	rows := connectorJSON[[]testConnectorCatalogRow](t, api, connectorsPath)
	if len(rows) != len(want) {
		t.Fatalf("directory = %+v", rows)
	}
	for _, row := range rows {
		expected, ok := want[row.ID]
		if !ok {
			t.Fatalf("unexpected connector row %+v", row)
		}
		expected.ID, expected.Name, expected.Description = row.ID, "Test "+row.ID, "A test connection"
		expected.AllowedActions = []string{}
		if !reflect.DeepEqual(row, expected) {
			t.Fatalf("connector %s = %+v, want %+v", row.ID, row, expected)
		}
		detail := connectorJSON[testConnectorCatalogRow](t, api, connectorsPath+"/"+row.ID)
		if !reflect.DeepEqual(detail, expected) {
			t.Fatalf("details for %s = %+v, want %+v", row.ID, detail, expected)
		}
		delete(want, row.ID)
	}
	connectorRequest(t, api, connectorsPath+"/unregistered", http.StatusNotFound)
}

func TestConnectorCatalogProjectsRegisteredPresentationMetadata(t *testing.T) {
	category := &connectorcontract.Category{ID: "research", Title: "研究"}
	listed := connectorFixture("listed", connector.Status{Available: true})
	listed.Definition.Category = category
	listed.Definition.Featured = true
	api := connectorAPI(t, listed, connectorFixture("ordinary", connector.Status{Available: true}))
	category.Title = "变更 registration 后的值"

	list := connectorJSON[[]json.RawMessage](t, api, connectorsPath)
	if len(list) != 2 {
		t.Fatalf("directory = %s, want both registered connectors", list)
	}
	var row connectorcontract.Entry
	if err := json.Unmarshal(list[0], &row); err != nil {
		t.Fatal(err)
	}
	if row.ID != "listed" || row.Category == nil || *row.Category != (connectorcontract.Category{ID: "research", Title: "研究"}) || !row.Featured {
		t.Fatalf("listed metadata = %+v, category = %+v", row, row.Category)
	}
	detail := connectorJSON[connectorcontract.Entry](t, api, connectorsPath+"/listed")
	if !reflect.DeepEqual(row, detail) {
		t.Fatalf("detail and directory projections differ: %+v, %+v", detail, row)
	}
	var ordinary map[string]json.RawMessage
	if err := json.Unmarshal(list[1], &ordinary); err != nil {
		t.Fatal(err)
	}
	if ordinary["category"] != nil || ordinary["featured"] != nil {
		t.Fatalf("ordinary connector has synthesized metadata: %s", list[1])
	}
}

type testConnectorAccountView struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	IsDefault   bool   `json:"isDefault"`
	NeedsReauth bool   `json:"needsReauth"`
}

type testConnectorScopeView struct {
	Status         string   `json:"status"`
	RequiredScopes []string `json:"requiredScopes"`
	GrantedScopes  []string `json:"grantedScopes"`
	AccountID      string   `json:"accountId"`
}

func TestConnectorScopeStatusUsesCurrentAccount(t *testing.T) {
	const unrelatedScope = "unrelated-scope"
	calendarStatus := connector.Status{
		Available: true,
		Accounts: []connectorcontract.LinkedAccount{
			{
				Account: connectorcontract.Account{ID: "first", Name: "Work", IsDefault: true, NeedsReauth: true},
				Grants:  connectorcontract.ScopeSet{Known: true, Scopes: []string{"read"}},
			},
			{
				Account: connectorcontract.Account{ID: "second", Name: "Personal"},
				Grants:  connectorcontract.ScopeSet{Known: true, Scopes: []string{"read", "write", unrelatedScope}},
			},
			{Account: connectorcontract.Account{ID: "third", Name: "Pending"}},
		},
	}
	calendar := connectorFixture("calendar", calendarStatus)
	calendar.Status = func(context.Context) (connector.Status, error) { return calendarStatus, nil }
	calendar.Definition.SupportsMultipleAccounts = true
	calendar.Definition.Methods = []connectorcontract.Method{
		{ID: "edit", Name: "Edit an event", RequiredScopes: []string{"read", "write"}},
	}
	storage := connectorFixture("storage", connector.Status{
		Available: true,
		Accounts: []connectorcontract.LinkedAccount{
			{Account: connectorcontract.Account{ID: "storage-account", Name: "Storage"}},
		},
	})
	api := connectorAPI(t, calendar, storage)

	response := connectorRequest(t, api, connectorsPath+"/calendar/accounts", http.StatusOK)
	var accounts []testConnectorAccountView
	if err := json.Unmarshal(response.Body.Bytes(), &accounts); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(response.Body.String(), unrelatedScope) {
		t.Fatal("account list exposed the account's grant set")
	}
	wantAccounts := map[string]testConnectorAccountView{
		"first":  {ID: "first", Name: "Work", IsDefault: true, NeedsReauth: true},
		"second": {ID: "second", Name: "Personal"},
		"third":  {ID: "third", Name: "Pending"},
	}
	if len(accounts) != len(wantAccounts) {
		t.Fatalf("calendar accounts = %+v", accounts)
	}
	for _, account := range accounts {
		if account != wantAccounts[account.ID] {
			t.Fatalf("unexpected calendar account: %+v", account)
		}
		delete(wantAccounts, account.ID)
	}
	connectorRequest(t, api, connectorsPath+"/storage/accounts", http.StatusNotFound)

	const scopePath = connectorsPath + "/calendar/scopes/edit/status"
	for _, tc := range []struct {
		query, account, status string
		grant                  []string
	}{
		{"", "first", "missing", []string{"read"}},
		{"?accountId=second", "second", "granted", []string{"read", "write"}},
		{"?accountId=third", "third", "unknown", nil},
	} {
		scope := connectorJSON[testConnectorScopeView](t, api, scopePath+tc.query)
		if scope.Status != tc.status || scope.AccountID != tc.account ||
			!reflect.DeepEqual(scope.RequiredScopes, []string{"read", "write"}) ||
			!reflect.DeepEqual(scope.GrantedScopes, tc.grant) {
			t.Fatalf("%s: scope status = %+v", tc.query, scope)
		}
	}
	foreign := connectorRequest(t, api, scopePath+"?accountId=storage-account", http.StatusNotFound)
	missing := connectorRequest(t, api, scopePath+"?accountId=absent", http.StatusNotFound)
	if foreign.Body.String() != missing.Body.String() {
		t.Fatal("foreign and unknown accounts have distinguishable errors")
	}
	for _, query := range []string{"?accountId=", "?accountId=first&accountId=second", "?accountId=%ZZ"} {
		connectorRequest(t, api, scopePath+query, http.StatusBadRequest)
	}
	connectorRequest(t, api, connectorsPath+"/calendar/scopes/absent/status", http.StatusNotFound)

	calendarStatus.Accounts[0].Grants = connectorcontract.ScopeSet{Known: true, Scopes: []string{"read", "write"}}
	refreshed := connectorJSON[testConnectorScopeView](t, api, scopePath)
	if refreshed.Status != "granted" || refreshed.AccountID != "first" {
		t.Fatalf("scope lookup did not observe updated permissions: %+v", refreshed)
	}
	calendarStatus.Accounts[0].Grants = connectorcontract.ScopeSet{Known: true}
	revoked := connectorJSON[testConnectorScopeView](t, api, scopePath)
	if revoked.Status != "missing" || revoked.AccountID != "first" || revoked.GrantedScopes == nil || len(revoked.GrantedScopes) != 0 {
		t.Fatalf("scope lookup did not distinguish revoked permissions from unknown: %+v", revoked)
	}
	calendarStatus.Accounts[0].IsDefault = false
	ambiguous := connectorJSON[testConnectorScopeView](t, api, scopePath)
	if ambiguous.Status != "unknown" || ambiguous.AccountID != "" {
		t.Fatalf("scope lookup chose an account without a default: %+v", ambiguous)
	}
}

func TestConnectorCatalogRejectsCrossOrigin(t *testing.T) {
	calls := 0
	entry := connectorFixture("calendar", connector.Status{})
	entry.Status = func(context.Context) (connector.Status, error) {
		calls++
		return connector.Status{Available: true}, nil
	}
	api := connectorAPI(t, entry)
	request := httptest.NewRequest(http.MethodGet, "http://localhost"+connectorsPath, nil)
	request.Header.Set("Origin", "http://localhost:8080")
	response := httptest.NewRecorder()
	api.ServeHTTP(response, request)
	if response.Code != http.StatusForbidden || calls != 0 {
		t.Fatalf("cross-origin list: status %d, status-source calls %d", response.Code, calls)
	}

	response = connectorRequest(t, api, connectorsPath, http.StatusOK)
	if response.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("directory cache policy is %q", response.Header().Get("Cache-Control"))
	}
}

func TestConnectorScopeStatusWithoutLinkedAccounts(t *testing.T) {
	methods := []connectorcontract.Method{{ID: "inspect", Name: "Inspect", RequiredScopes: []string{"read"}}}
	policy := connectorFixture("policy", connector.Status{
		Available: true,
		Policy:    connectorcontract.ScopeSet{Known: true, Scopes: []string{"read"}},
	})
	policy.Definition.ManagementKind = connectorcontract.PolicyOnly
	policy.Definition.Methods = methods
	unlinked := connectorFixture("unlinked", connector.Status{Available: true})
	unlinked.Definition.Methods = methods
	api := connectorAPI(t, policy, unlinked)

	got := connectorJSON[testConnectorScopeView](t, api, connectorsPath+"/policy/scopes/inspect/status")
	if got.Status != "granted" || got.AccountID != "" || !reflect.DeepEqual(got.GrantedScopes, []string{"read"}) {
		t.Fatalf("policy scope = %+v", got)
	}
	connectorRequest(t, api, connectorsPath+"/policy/scopes/inspect/status?accountId=foreign", http.StatusNotFound)
	got = connectorJSON[testConnectorScopeView](t, api, connectorsPath+"/unlinked/scopes/inspect/status")
	if got.Status != "missing" || got.GrantedScopes == nil || len(got.GrantedScopes) != 0 {
		t.Fatalf("unlinked scope = %+v", got)
	}
}

func TestConnectorStatusRedactsSourceErrors(t *testing.T) {
	const sentinel = "test-credential-sentinel"
	entry := connectorFixture("calendar", connector.Status{})
	entry.Definition.Methods = []connectorcontract.Method{
		{ID: "edit", Name: "Edit an event", RequiredScopes: []string{"write"}},
	}
	entry.Definition.SupportsMultipleAccounts = true
	entry.Status = func(context.Context) (connector.Status, error) {
		return connector.Status{}, errors.New("source error: " + sentinel)
	}
	api := connectorAPI(t, entry)
	for _, path := range []string{
		connectorsPath,
		connectorsPath + "/calendar",
		connectorsPath + "/calendar/accounts",
		connectorsPath + "/calendar/scopes/edit/status",
	} {
		t.Run(path, func(t *testing.T) {
			response := connectorRequest(t, api, path, http.StatusServiceUnavailable)
			if body := strings.TrimSpace(response.Body.String()); body != `{"error":"connector status is unavailable","code":"unavailable"}` {
				t.Fatalf("unexpected status-source error response: %s", body)
			}
		})
	}
	connectorRequest(t, api, connectorsPath+"/calendar/scopes/nonexistent/status", http.StatusNotFound)
}
