package remote

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"

	connectorcontract "github.com/dearsprout/sprout/internal/capabilities/connector"
)

func SyncDigest(value any) string {
	wire, _ := json.Marshal(value)
	digest := sha256.Sum256(wire)
	return hex.EncodeToString(digest[:])
}

func CanonicalScopes(scopes []string) []string {
	result := append([]string{}, scopes...)
	slices.Sort(result)
	return slices.Compact(result)
}

type scopeEvidence struct {
	MethodID string
	Required []string
	Granted  []string
	Status   connectorcontract.AccessState
}

func AccessAllowed(access connectorcontract.Access, method connectorcontract.Method, account string) bool {
	if access.Status != connectorcontract.Granted || access.AccountID != account {
		return false
	}
	for _, scopes := range [][]string{method.RequiredScopes, access.RequiredScopes} {
		for _, scope := range scopes {
			if access.GrantedScopes == nil || !slices.Contains(*access.GrantedScopes, scope) {
				return false
			}
		}
	}
	return true
}

// Class binds a declared data class to its governing method.
type Class struct {
	Name           string
	Governor       connectorcontract.Method
	ApprovalPolicy string
}

// SyncEvidence describes this live check. The catalog binds it to the
// current plan and response policy and repeats the check before release.
type SyncEvidence struct {
	PermissionRevision, ScopeDigest string
	Exclusions                      []string
}

func (g *Gateway) CheckSync(ctx context.Context, job connectorcontract.SyncJob, methodID string, method connectorcontract.Method, multi bool, classes []Class) (SyncEvidence, error) {
	var empty SyncEvidence
	row, err := g.connectorRow(ctx, job.ConnectorID)
	if err != nil {
		return empty, err
	}
	if row.State != "connected" || !multi && row.NeedsReauth {
		return empty, connectorcontract.ErrPermissionDenied
	}
	permissions, err := g.ReadMethodPermissions(ctx, job.ConnectorID)
	if err != nil {
		return empty, err
	}
	mode, err := permissions.MethodMode(methodID)
	if err != nil {
		return empty, err
	}
	if mode != "allow" {
		return empty, connectorcontract.ErrPermissionDenied
	}
	queryAccount := ""
	if multi {
		queryAccount = job.AccountID
		accounts, err := g.Accounts(ctx, job.ConnectorID)
		if err != nil {
			return empty, err
		}
		found := 0
		for _, linked := range accounts {
			if linked.ID == job.AccountID {
				if linked.NeedsReauth {
					return empty, connectorcontract.ErrPermissionDenied
				}
				found++
			}
		}
		if found != 1 {
			return empty, connectorcontract.ErrPermissionDenied
		}
	}
	var scopes []scopeEvidence
	checkAccess := func(m connectorcontract.Method) (bool, error) {
		access, err := g.Access(ctx, job.ConnectorID, m, queryAccount)
		if err != nil {
			return false, err
		}
		if access.AccountID != job.AccountID {
			return false, connectorcontract.ErrPermissionDenied
		}
		var granted []string
		if access.GrantedScopes != nil {
			granted = *access.GrantedScopes
		}
		required := append(slices.Clone(m.RequiredScopes), access.RequiredScopes...)
		scopes = append(scopes, scopeEvidence{m.ID, CanonicalScopes(required), CanonicalScopes(granted), access.Status})
		return AccessAllowed(access, m, job.AccountID), nil
	}
	allowed, err := checkAccess(method)
	if err != nil {
		return empty, err
	}
	if !allowed {
		return empty, connectorcontract.ErrPermissionDenied
	}
	exclusions := []string{}
	governors := map[string]bool{}
	for _, class := range classes {
		governor := class.Governor
		if governor.ID == "" {
			return empty, connectorcontract.ErrPermissionDenied
		}
		expose, checked := governors[governor.ID]
		if !checked {
			mode, err := permissions.MethodMode(governor.ID)
			if err != nil {
				return empty, connectorcontract.ErrPermissionDenied
			}
			if mode == "allow" && class.ApprovalPolicy == "" {
				expose, err = checkAccess(governor)
				if err != nil {
					return empty, connectorcontract.ErrPermissionDenied
				}
			}
			governors[governor.ID] = expose
		}
		if !expose {
			exclusions = append(exclusions, class.Name)
		}
	}
	slices.Sort(exclusions)
	slices.SortFunc(scopes, func(a, b scopeEvidence) int {
		if a.MethodID < b.MethodID {
			return -1
		}
		if a.MethodID > b.MethodID {
			return 1
		}
		return 0
	})
	return SyncEvidence{PermissionRevision: permissions.Revision, ScopeDigest: SyncDigest(scopes), Exclusions: exclusions}, nil
}
