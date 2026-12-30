package connector

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/connector/remote"
	connectorcontract "github.com/dearsprout/sprout/internal/capabilities/connector"
)

func TestSyncAuthorizationChecksEveryPageRelease(t *testing.T) {
	for _, test := range []struct {
		name     string
		mutation int32
	}{
		{"stable", 0}, {"deny", 1}, {"ask", 2}, {"restricted", 3}, {"scope revoked", 4},
		{"gateway adds required scope", 5}, {"different account", 6}, {"reauth", 7},
		{"scope unknown", 8}, {"policy unavailable", 9}, {"permission revision changes", 10}, {"scope ordering is stable", 11},
	} {
		t.Run(test.name, func(t *testing.T) {
			var state atomic.Int32
			gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/connectors":
					if state.Load() == 7 {
						fmt.Fprint(w, `[{"id":"fixture","state":"connected","needs_reauth":true}]`)
						return
					}
					fmt.Fprint(w, `[{"id":"fixture","state":"connected"}]`)
				case "/api/connectors/fixture/permissions":
					if state.Load() == 9 {
						http.Error(w, "fixture unavailable", 503)
						return
					}
					mode := "allow"
					if state.Load() == 1 {
						mode = "deny"
					}
					if state.Load() == 2 {
						mode = "ask"
					}
					extra := ""
					if state.Load() == 10 {
						extra = `,{"key":"other.read","mode":"deny"}`
					}
					fmt.Fprintf(w, `{"sections":[{"groups":[{"methods":[{"key":"events.list","mode":%q,"restricted":%t}%s]}]}]}`, mode, state.Load() == 3, extra)
				case "/api/connectors/fixture/scopes/events.list/status":
					account, status := "test-account", "granted"
					required, granted := []string{"read"}, []string{"read", "extra"}
					switch state.Load() {
					case 11:
						required = []string{"read", "read"}
						granted = []string{"extra", "read", "read"}
					case 4:
						granted = []string{}
					case 5:
						required = append(required, "new-scope")
					case 6:
						account = "another-account"
					case 8:
						status = "unknown"
					}
					json.NewEncoder(w).Encode(map[string]any{"status": status, "account_id": account, "required_scopes": required, "granted_scopes": granted})
				default:
					t.Errorf("unexpected path %s", r.URL.Path)
					http.NotFound(w, r)
				}
			}))
			defer gateway.Close()
			transport, err := remote.New(gateway.URL, "", "")
			if err != nil {
				t.Fatal(err)
			}
			driver := writeSyncExecutable(t, "driver", `/bin/cat >/dev/null
printf called >"$(/usr/bin/dirname "$0")/called"
printf '%s\n' '{"sync":{"cursor":"new","more":false,"observations":[{"id":"entry","evidence":{"title":"fixture"}}]}}'
`)
			pkg := Package{Definition: connectorcontract.Definition{ID: "fixture", Name: "Fixture", ManagementKind: connectorcontract.Auth}, Executable: "fixture",
				Methods:  map[string]ManifestMethod{"events.list": {Method: connectorcontract.Method{ID: "events.list", RequiredScopes: []string{"read"}}, Section: "read", Permission: "allow"}},
				Commands: map[string]string{"events.list": "events.list"}, Sync: &Sync{FetchKind: "calendar", CadenceMinutes: 60, ReadMethods: []string{"events.list"}}}
			binding := &packageBinding{pkg: pkg, gateway: transport, executor: driver}
			catalog, err := New(Registration{Definition: pkg.Definition, Status: binding.status, binding: binding})
			if err != nil {
				t.Fatal(err)
			}
			target := SyncTarget{ConnectorID: "fixture", AccountID: "test-account", Generation: 1, Commands: map[string]string{"events.list": "events.list"}}
			before, err := catalog.AuthorizeSyncRead(t.Context(), target, "events.list")
			if err != nil || !before.Valid() || before.Digest() == "" {
				t.Fatalf("initial receipt %+v %v", before, err)
			}
			if _, err = os.Stat(filepath.Join(filepath.Dir(driver), "called")); !os.IsNotExist(err) {
				t.Fatal("authorization invoked driver")
			}
			called := filepath.Join(filepath.Dir(driver), "called")
			base := transport.HTTP.Transport
			transport.HTTP.Transport = serviceRoundTrip(func(r *http.Request) (*http.Response, error) {
				if _, err := os.Stat(called); err == nil {
					state.Store(test.mutation)
				}
				return base.RoundTrip(r)
			})
			page, err := catalog.ReadSyncPage(t.Context(), target, time.Now(), "events.list", "")
			if _, statErr := os.Stat(called); statErr != nil {
				t.Fatal("fixture driver not executed", statErr)
			}
			if test.mutation != 0 && test.mutation != 11 {
				if !errors.Is(err, connectorcontract.ErrInvocationUnknown) || page.Authorization != nil || len(page.Observations) != 0 || page.Cursor != "" {
					t.Fatalf("released revoked page %+v %v", page, err)
				}
				return
			}
			if err != nil || page.Authorization == nil || page.Authorization.Digest() != before.Digest() || len(page.Observations) != 1 {
				t.Fatalf("page %+v %v", page, err)
			}
			target.Generation++
			next, err := catalog.AuthorizeSyncRead(t.Context(), target, "events.list")
			if err != nil || next.Digest() == before.Digest() {
				t.Fatal("generation not bound", err)
			}
			binding.dataClassAdapter = []string{"new-adapter"}
			changed, err := catalog.AuthorizeSyncRead(t.Context(), target, "events.list")
			if err != nil || next.PolicyDigest == changed.PolicyDigest {
				t.Fatal("adapter identity not bound", err)
			}
		})
	}
}
