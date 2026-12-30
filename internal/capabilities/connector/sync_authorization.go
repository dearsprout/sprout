package connector

import (
	"crypto/sha256"
	"encoding/hex"
	"slices"
)

// SyncAuthorization records a live read-policy check, not a grant for a
// session or proof that a historical page was read under this policy. The host
// must bind a newly protected page to its current primary and recheck on use.
// Digests contain no credentials, account display names or gateway responses.
type SyncAuthorization struct {
	ConnectorID         string   `json:"connectorId"`
	AccountID           string   `json:"accountId"`
	Generation          int64    `json:"generation"`
	Plan                string   `json:"plan"`
	MethodID            string   `json:"methodId"`
	PermissionRevision  string   `json:"permissionRevision"`
	ScopeDigest         string   `json:"scopeDigest"`
	PolicyDigest        string   `json:"policyDigest"`
	DataClassExclusions []string `json:"dataClassExclusions"`
}

// Valid checks receipt structure; callers must still obtain a current receipt
// from AuthorizeSyncRead. An arbitrary valid struct is not authorization.
func (a SyncAuthorization) Valid() bool {
	if !validID.MatchString(a.ConnectorID) || !validID.MatchString(a.AccountID) || !validID.MatchString(a.MethodID) || a.Generation <= 0 {
		return false
	}
	for _, digest := range []string{a.Plan, a.PermissionRevision, a.ScopeDigest, a.PolicyDigest} {
		raw, err := hex.DecodeString(digest)
		if err != nil || len(raw) != sha256.Size || hex.EncodeToString(raw) != digest {
			return false
		}
	}
	for i, class := range a.DataClassExclusions {
		if !validID.MatchString(class) || i > 0 && a.DataClassExclusions[i-1] >= class {
			return false
		}
	}
	return true
}

func (a SyncAuthorization) Digest() string {
	if !a.Valid() {
		return ""
	}
	a.DataClassExclusions = slices.Clone(a.DataClassExclusions)
	if a.DataClassExclusions == nil {
		a.DataClassExclusions = []string{}
	}
	return packageSyncDigest(a)
}
