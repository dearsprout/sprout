package remote

import (
	"testing"

	connectorcontract "github.com/dearsprout/sprout/internal/capabilities/connector"
)

func TestSyncAuthorizationStructureAndStableDigest(t *testing.T) {
	digest := SyncDigest("fixture")
	a := connectorcontract.SyncAuthorization{ConnectorID: "fixture", AccountID: "account", Generation: 1, Plan: digest, MethodID: "events.list", PermissionRevision: digest, ScopeDigest: digest, PolicyDigest: digest}
	if !a.Valid() {
		t.Fatal("valid receipt rejected")
	}
	before := a.Digest()
	a.DataClassExclusions = []string{}
	if a.Digest() != before {
		t.Fatal("nil and empty exclusions differ")
	}
	a.DataClassExclusions = []string{"b", "a"}
	if a.Valid() || a.Digest() != "" {
		t.Fatal("unordered exclusions accepted")
	}
	a.DataClassExclusions = []string{"a", "a"}
	if a.Valid() {
		t.Fatal("duplicate exclusions accepted")
	}
	a.DataClassExclusions = nil
	a.ScopeDigest = ""
	if a.Valid() {
		t.Fatal("missing scope evidence accepted")
	}
}
