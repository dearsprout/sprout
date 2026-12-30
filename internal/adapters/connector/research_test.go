package connector

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/dearsprout/sprout/internal/adapters/connector/remote"
	connectorcontract "github.com/dearsprout/sprout/internal/capabilities/connector"
)

type researchDenyTransport struct{ calls atomic.Int64 }

func (d *researchDenyTransport) RoundTrip(*http.Request) (*http.Response, error) {
	d.calls.Add(1)
	return nil, errors.New("research must not make HTTP requests")
}

func TestResearchDefinitionsNeverReadStatusOrRunDriver(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "driver-invoked")
	driver := filepath.Join(dir, "private-driver-path")
	// A synthetic driver records any attempted dispatch; no real credentials or
	// outside service is used. The research method must not execute this file.
	if err := os.WriteFile(driver, []byte("#!/bin/sh\nprintf invoked > '"+marker+"'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	transport := &researchDenyTransport{}
	const endpoint = "https://research-forbidden.invalid/private-gateway"
	gate, err := remote.New(endpoint, "private-gateway-credential", "")
	if err != nil {
		t.Fatal(err)
	}
	gate.HTTP.Transport = transport
	methods := []connectorcontract.Method{{ID: "write.item", Name: "Write item", RequiredScopes: []string{"write.scope"}},
		{ID: "read.item", Name: "Read item", RequiredScopes: []string{"read.scope"}}}
	pkg := Package{
		Directory: "private-package-directory", Authorize: "private-auth-command", Executable: "private-binary",
		Methods: map[string]ManifestMethod{
			"read.item":  {Method: methods[1], Section: "read", Permission: "allow"},
			"write.item": {Method: methods[0], Section: "write", Permission: "allow", ApprovalPolicy: "fresh_consent_only"},
		},
		Commands: map[string]string{"read": "read.item", "write": "write.item", "unmapped": ""},
	}
	var statusCalls atomic.Int64
	status := func(context.Context) (Status, error) {
		statusCalls.Add(1)
		return Status{Available: true, RemoteConnected: true, AccountsKnown: true,
			Accounts: []connectorcontract.LinkedAccount{{Account: connectorcontract.Account{ID: "private-account-id", Name: "private-account-name"}}}}, nil
	}
	registrations := []Registration{
		{Definition: connectorcontract.Definition{ID: "z.driver", Name: "Driver", ManagementKind: connectorcontract.Auth, Methods: methods},
			Status: status, binding: &packageBinding{pkg: pkg, executor: driver, gateway: gate}},
		{Definition: connectorcontract.Definition{ID: "a.builtin", Name: "Builtin", ManagementKind: connectorcontract.Auth, Methods: methods},
			Status: status, binding: &packageBinding{pkg: pkg, local: &builtins{}}},
		{Definition: connectorcontract.Definition{ID: "b.unconfigured", Name: "Unconfigured", ManagementKind: connectorcontract.Auth, Methods: methods},
			Status: status, binding: &packageBinding{pkg: pkg}},
		{Definition: connectorcontract.Definition{ID: "c.metadata", Name: "Metadata", ManagementKind: connectorcontract.PolicyOnly, Methods: methods}, Status: status},
	}
	catalog, err := New(registrations...)
	if err != nil {
		t.Fatal(err)
	}
	got := catalog.ResearchDefinitions(true)
	if len(got) != 4 || got[0].ID != "a.builtin" || got[3].ID != "z.driver" {
		t.Fatalf("unstable or missing definitions: %+v", got)
	}
	for _, row := range got {
		if !row.Registered || row.Connection != "unknown" || row.Access != connectorcontract.Unknown || row.Consent != "unknown" || len(row.Methods) != 2 {
			t.Fatalf("research claimed authority: %+v", row)
		}
		if row.Methods[0].ID != "read.item" || row.Methods[1].ID != "write.item" {
			t.Fatal("methods are not deterministic")
		}
		if row.ID == "c.metadata" {
			if row.ExecutionPath != "none" || row.DriverConfigured || len(row.Commands) != 0 || row.Methods[0].DefaultPermission != "unknown" {
				t.Fatalf("metadata registration invented a runtime: %+v", row)
			}
			continue
		}
		if len(row.Commands) != 3 || row.Commands[1].Name != "unmapped" || row.Commands[1].Method != "" || row.Commands[1].DefaultPermission != "unknown" {
			t.Fatalf("unmapped command falsely granted: %+v", row.Commands)
		}
		if row.Methods[0].DefaultPermission != "allow" || row.Methods[1].DefaultPermission != "allow" || row.Methods[1].ApprovalPolicy != "fresh_consent_only" {
			t.Fatal("default permission was confused with runtime consent")
		}
	}
	if got[0].ExecutionPath != "builtin" || !got[0].DriverConfigured || got[1].ExecutionPath != "package_driver" || got[1].DriverConfigured || !got[3].DriverConfigured {
		t.Fatal("configured execution paths are incorrect")
	}
	// Deep mutation of a returned projection must affect neither the catalog,
	// another command's scope slice nor future projections.
	baseline, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	got[0].Methods[0].RequiredScopes[0] = "mutated-method"
	got[0].Commands[0].RequiredScopes[0] = "mutated-command"
	got[0].Name, got[0].Commands[0].Name = "mutated", "mutated"
	again, err := json.Marshal(catalog.ResearchDefinitions(true))
	if err != nil || string(again) != string(baseline) {
		t.Fatalf("returned data aliases the catalog: %v", err)
	}
	for _, private := range []string{marker, driver, "private-account-id", "private-account-name", "private-gateway-credential", "private-package-directory", "private-auth-command", "private-binary", endpoint} {
		if strings.Contains(string(again), private) {
			t.Fatalf("research exposed private binding data: %q", private)
		}
	}
	if statusCalls.Load() != 0 || transport.calls.Load() != 0 {
		t.Fatalf("research attempted live access: status=%d HTTP=%d", statusCalls.Load(), transport.calls.Load())
	}
	if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("research invoked the driver")
	}
}

func TestResearchDefinitionsEmptyAndConcurrentCopies(t *testing.T) {
	var absent *Catalog
	for _, c := range []*Catalog{absent, {}} {
		if got := c.ResearchDefinitions(true); got == nil || len(got) != 0 {
			t.Fatalf("empty catalog: %+v", got)
		}
	}
	catalog, err := New(Registration{
		Definition: connectorcontract.Definition{ID: "fixture", Name: "Fixture", ManagementKind: connectorcontract.PolicyOnly,
			Methods: []connectorcontract.Method{{ID: "read", Name: "Read", RequiredScopes: []string{"scope"}}}},
		Status: func(context.Context) (Status, error) { panic("Status must not be called") },
	})
	if err != nil {
		t.Fatal(err)
	}
	baseline := catalog.ResearchDefinitions(true)
	var workers sync.WaitGroup
	for range 12 {
		workers.Go(func() {
			for range 30 {
				got := catalog.ResearchDefinitions(true)
				got[0].Methods[0].RequiredScopes[0] = "local mutation"
			}
		})
	}
	workers.Wait()
	if !reflect.DeepEqual(catalog.ResearchDefinitions(true), baseline) {
		t.Fatal("concurrent caller mutation changed the catalog")
	}
}
