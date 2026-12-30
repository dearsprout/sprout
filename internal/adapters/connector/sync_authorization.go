package connector

import (
	"context"
	"slices"

	"github.com/dearsprout/sprout/internal/adapters/connector/remote"
	connectorcontract "github.com/dearsprout/sprout/internal/capabilities/connector"
)

// AuthorizeSyncRead performs real gateway checks but never invokes the
// driver or reads cached observation content. Gateway lookups are separate;
// this receipt cannot attest an unobservable remote revoke/regrant interval.
func (c *Catalog) AuthorizeSyncRead(ctx context.Context, target SyncTarget, methodID string) (connectorcontract.SyncAuthorization, error) {
	var empty connectorcontract.SyncAuthorization
	job, err := c.SyncJob(target)
	if err != nil {
		return empty, err
	}
	entry, err := c.find(target.ConnectorID)
	if err != nil {
		return empty, err
	}
	binding := entry.binding
	method, found := binding.pkg.Methods[methodID]
	if !found || !slices.Contains(job.Methods, methodID) || method.Section != "read" || method.Permission != "allow" || method.ApprovalPolicy != "" {
		return empty, connectorcontract.ErrPermissionDenied
	}
	classes := make([]remote.Class, 0, len(method.DataClasses))
	for _, class := range method.DataClasses {
		governor := binding.pkg.Methods[binding.pkg.DataClassGovernors[class]]
		classes = append(classes, remote.Class{Name: class, Governor: governor.Method, ApprovalPolicy: governor.ApprovalPolicy})
	}
	evidence, err := binding.gateway.CheckSync(ctx, job, methodID, method.Method, entry.Definition.SupportsMultipleAccounts, classes)
	if err != nil {
		return empty, err
	}
	exclusions := evidence.Exclusions
	policy, err := binding.responsePolicy(method)
	if err != nil {
		return empty, err
	}
	// Bind the configured protector identity as well as its policy. The catalog
	// is immutable; replacing executable bytes in place requires host generation
	// rotation, just as replacing the configured driver does.
	guard := ""
	if method.ResponseGuard == verificationCodeGuard {
		guard = binding.responseGuard
	}
	policyDigest := remote.SyncDigest(struct {
		Version                      int
		Policy, Guard, DeclaredGuard string
		Classes                      map[string]string
		Adapters, Exclusions         []string
	}{1, policy, guard, method.ResponseGuard, binding.pkg.methodDataClasses(method), remote.CanonicalScopes(binding.dataClassAdapter), exclusions})
	result := connectorcontract.SyncAuthorization{ConnectorID: target.ConnectorID, AccountID: target.AccountID, Generation: target.Generation, Plan: job.Plan, MethodID: methodID, PermissionRevision: evidence.PermissionRevision, ScopeDigest: evidence.ScopeDigest, PolicyDigest: policyDigest, DataClassExclusions: exclusions}
	if !result.Valid() {
		return empty, connectorcontract.ErrUnavailable
	}
	return result, nil
}
