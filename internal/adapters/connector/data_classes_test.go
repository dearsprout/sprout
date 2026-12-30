package connector

import (
	connectorcontract "github.com/dearsprout/sprout/internal/capabilities/connector"
)

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
)

const (
	packageClassAccountA = "class-account-a"
	packageClassAccountB = "class-account-b"
	packageClassFull     = `{"summary":"visible record","draft":"synthetic private draft"}`
	packageClassFiltered = `{"summary":"visible record"}`
)

type packageClassFixtureOptions struct {
	adapter          bool
	grantA           bool
	unboundGovernor  bool
	revokeInDriver   bool
	exclusionReceipt string
}

type packageClassFixture struct {
	catalog  *Catalog
	governor atomic.Value
	callLog  string
}

func TestDataClassesUseTheInvokedAccount(t *testing.T) {
	f := newClassFixture(t, packageClassFixtureOptions{adapter: true})
	a := connectorcontract.Invocation{Command: "record-list"}
	aPlan, err := f.catalog.PrepareInvocation(t.Context(), "fixture", a)
	if err != nil || aPlan.Account != packageClassAccountA {
		t.Fatalf("default account plan selected %q: %v", aPlan.Account, err)
	}
	result, err := f.catalog.InvokeApproved(t.Context(), "fixture", a, aPlan.Digest)
	if err != nil || string(result) != packageClassFiltered {
		t.Fatalf("account A should only receive the filtered result, got %s: %v", result, err)
	}

	b := connectorcontract.Invocation{Command: "record-list", AccountID: packageClassAccountB}
	bPlan, err := f.catalog.PrepareInvocation(t.Context(), "fixture", b)
	if err != nil || bPlan.Account != packageClassAccountB {
		t.Fatalf("explicit account plan selected %q: %v", bPlan.Account, err)
	}
	result, err = f.catalog.InvokeApproved(t.Context(), "fixture", b, bPlan.Digest)
	if err != nil || string(result) != packageClassFull {
		t.Fatalf("a complete grant on account B should preserve its result, got %s: %v", result, err)
	}
	f.expectCalls(t, packageClassAccountA+":excluded\n"+packageClassAccountB+":full\n")
}

func TestDataClassPolicyChangeInvalidatesApproval(t *testing.T) {
	f := newClassFixture(t, packageClassFixtureOptions{adapter: true, grantA: true})
	input := connectorcontract.Invocation{Command: "record-list", AccountID: packageClassAccountA}
	prior, err := f.catalog.PrepareInvocation(t.Context(), "fixture", input)
	if err != nil {
		t.Fatal(err)
	}
	f.governor.Store("ask")
	current, err := f.catalog.PrepareInvocation(t.Context(), "fixture", input)
	if err != nil {
		t.Fatal(err)
	}
	if current.Digest == prior.Digest {
		t.Fatal("approval digest did not reflect changed output constraints")
	}
	if body, err := f.catalog.InvokeApproved(t.Context(), "fixture", input, prior.Digest); !errors.Is(err, connectorcontract.ErrPermissionDenied) || len(body) != 0 {
		t.Fatalf("old approval unexpectedly released data, response present=%t: %v", len(body) != 0, err)
	}
	f.expectCalls(t, "")
	body, err := f.catalog.InvokeApproved(t.Context(), "fixture", input, current.Digest)
	if err != nil || string(body) != packageClassFiltered {
		t.Fatalf("current approval should only receive the filtered result, got %s: %v", body, err)
	}
	f.expectCalls(t, packageClassAccountA+":excluded\n")
}

func TestDataClassRevocationWithholdsInFlightResult(t *testing.T) {
	f := newClassFixture(t, packageClassFixtureOptions{adapter: true, grantA: true, revokeInDriver: true})
	input := connectorcontract.Invocation{Command: "record-list", AccountID: packageClassAccountA}
	plan, err := f.catalog.PrepareInvocation(t.Context(), "fixture", input)
	if err != nil {
		t.Fatal(err)
	}
	body, err := f.catalog.InvokeApproved(t.Context(), "fixture", input, plan.Digest)
	if !errors.Is(err, connectorcontract.ErrResponseWithheld) || len(body) != 0 {
		t.Fatalf("revocation during dispatch unexpectedly released data, response present=%t: %v", len(body) != 0, err)
	}
	f.expectCalls(t, packageClassAccountA+":full\n")
}

func TestDataClassExclusionRequiresAnExplicitReceipt(t *testing.T) {
	t.Run("missing adapter", func(t *testing.T) {
		f := newClassFixture(t, packageClassFixtureOptions{grantA: true, unboundGovernor: true})
		input := connectorcontract.Invocation{Command: "record-list", AccountID: packageClassAccountA}
		if _, err := f.catalog.PrepareInvocation(t.Context(), "fixture", input); err == nil {
			t.Fatal("a grant with no verified account admitted an unfiltered invocation")
		}
		f.expectCalls(t, "")
	})
	for _, test := range []struct{ name, receipt string }{
		{"missing classes", packageClassFull},
		{"wrong class", `{"applied_data_class_exclusions":["different"],"result":` + packageClassFull + `}`},
		{"duplicate class", `{"applied_data_class_exclusions":["drafts","drafts"],"result":` + packageClassFull + `}`},
		{"duplicate acknowledgement", `{"applied_data_class_exclusions":["unrelated"],"applied_data_class_exclusions":["drafts"],"result":` + packageClassFull + `}`},
		{"duplicate result", `{"applied_data_class_exclusions":["drafts"],"result":{},"result":` + packageClassFull + `}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := newClassFixture(t, packageClassFixtureOptions{adapter: true, exclusionReceipt: test.receipt})
			input := connectorcontract.Invocation{Command: "record-list", AccountID: packageClassAccountA}
			plan, err := f.catalog.PrepareInvocation(t.Context(), "fixture", input)
			if err != nil {
				t.Fatal(err)
			}
			body, err := f.catalog.InvokeApproved(t.Context(), "fixture", input, plan.Digest)
			if !errors.Is(err, connectorcontract.ErrResponseWithheld) || len(body) != 0 {
				t.Fatalf("unverified exclusion unexpectedly released data, response present=%t: %v", len(body) != 0, err)
			}
			f.expectCalls(t, packageClassAccountA+":excluded\n")
		})
	}
}

func newClassFixture(t *testing.T, options packageClassFixtureOptions) *packageClassFixture {
	t.Helper()
	dir := t.TempDir()
	driver := filepath.Join(dir, "driver")
	f := &packageClassFixture{callLog: driver + ".calls"}
	f.governor.Store("allow")
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/connectors":
			fmt.Fprint(w, `[{"id":"fixture","state":"connected"}]`)
		case "/api/connectors/fixture/accounts":
			fmt.Fprintf(w, `[{"account_id":%q,"display_name":"Account A","is_default":true},{"account_id":%q,"display_name":"Account B"}]`,
				packageClassAccountA, packageClassAccountB)
		case "/api/connectors/fixture/permissions":
			mode := f.governor.Load().(string)
			// The fixture driver records dispatch before returning its result.
			if options.revokeInDriver {
				if _, err := os.Stat(f.callLog); err == nil {
					mode = "deny"
				}
			}
			fmt.Fprintf(w, `{"sections":[{"groups":[{"methods":[{"key":"records.list","mode":"allow"},{"key":"drafts.list","mode":%q}]}]}]}`, mode)
		case "/api/connectors/fixture/scopes/records.list/status", "/api/connectors/fixture/scopes/drafts.list/status":
			account := r.URL.Query().Get("account_id")
			if account != packageClassAccountA && account != packageClassAccountB {
				t.Error("scope lookup did not use a known account")
				http.Error(w, "scope requires exact account", http.StatusBadRequest)
				return
			}
			scopes := `["records.read"]`
			if r.URL.Path == "/api/connectors/fixture/scopes/drafts.list/status" {
				scopes = `[]`
				if account == packageClassAccountB || options.grantA {
					scopes = `["drafts.read"]`
				}
				if options.unboundGovernor {
					account = ""
				}
			}
			fmt.Fprintf(w, `{"status":"granted","account_id":%q,"granted_scopes":%s}`, account, scopes)
		default:
			t.Errorf("unexpected gateway request: %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(gateway.Close)
	write := func(path, contents string, mode os.FileMode) {
		t.Helper()
		if err := os.WriteFile(path, []byte(contents), mode); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(dir, "connector.yaml"), `id: fixture
title: Classified records
description: Isolated data class fixture
require_auth: true
`, 0600)
	write(filepath.Join(dir, "manifest.yaml"), `version: 1
connector: fixture
multi_account: {backend: fixture}
cli: {binary: fixture}
actions:
  read:
    default: allow
    label: Read
    methods:
      records.list:
        label: List records
        requires_scopes: [records.read]
      drafts.list:
        label: List drafts
        requires_scopes: [drafts.read]
data_classes:
  drafts:
    governed_by: drafts.list
    emitted_by: [records.list]
commands: {record-list: records.list}
`, 0600)
	receipt := options.exclusionReceipt
	if receipt == "" {
		receipt = `{"applied_data_class_exclusions":["drafts"],"result":` + packageClassFiltered + `}`
	}
	write(driver, `#!/bin/sh
set -eu
input=$(/bin/cat)
case "$input" in
  *'"account_id":"`+packageClassAccountA+`"'*) account=`+packageClassAccountA+`;;
  *'"account_id":"`+packageClassAccountB+`"'*) account=`+packageClassAccountB+`;;
  *) exit 2;;
esac
case "$input" in
  *'"data_class_exclusions":["drafts"]'*)
    printf '%s:excluded\n' "$account" >> "$0.calls"
    printf '%s\n' '`+receipt+`'
    ;;
  *'"data_class_exclusions"'*) exit 3;;
  *)
    printf '%s:full\n' "$account" >> "$0.calls"
    printf '%s\n' '`+packageClassFull+`'
    ;;
esac
`, 0700)
	config := Settings{Directory: dir, Origin: gateway.URL, Executor: driver}
	if options.adapter {
		config.DataClassAdapters = `{"fixture":["drafts"]}`
	}
	catalog, err := LoadCatalog(config)
	if err != nil {
		t.Fatal(err)
	}
	f.catalog = catalog
	return f
}

func (f *packageClassFixture) expectCalls(t *testing.T, expected string) {
	t.Helper()
	data, err := os.ReadFile(f.callLog)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	if string(data) != expected {
		t.Fatalf("driver calls %q, want %q", data, expected)
	}
}
