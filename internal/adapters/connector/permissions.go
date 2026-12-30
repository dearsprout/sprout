package connector

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"slices"

	"github.com/dearsprout/sprout/internal/adapters/connector/internal/manifest"
	connectorcontract "github.com/dearsprout/sprout/internal/capabilities/connector"
)

func (c *Catalog) MethodPermissions(ctx context.Context, id string) (connectorcontract.MethodPermissionSnapshot, error) {
	entry, err := c.find(id)
	if err != nil {
		return connectorcontract.MethodPermissionSnapshot{}, err
	}
	if entry.binding != nil && entry.binding.local != nil {
		return entry.binding.localPermissions(ctx, "", nil)
	}
	binding, err := c.permissionBinding(ctx, id)
	if err != nil {
		return connectorcontract.MethodPermissionSnapshot{}, err
	}
	return binding.gateway.ReadMethodPermissions(ctx, id)
}

func (c *Catalog) SetMethodPermission(ctx context.Context, id string, change connectorcontract.MethodPermissionChange) (connectorcontract.MethodPermissionSnapshot, error) {
	if !manifest.ValidID.MatchString(change.MethodID) || !manifest.ValidPermission(change.Mode) {
		return connectorcontract.MethodPermissionSnapshot{}, connectorcontract.ErrInvalidInvocation
	}
	return c.mutateMethodPermissions(ctx, id, change.Revision, &change)
}

func (c *Catalog) ResetMethodPermissions(ctx context.Context, id, revision string) (connectorcontract.MethodPermissionSnapshot, error) {
	return c.mutateMethodPermissions(ctx, id, revision, nil)
}

func (c *Catalog) permissionBinding(ctx context.Context, id string) (*packageBinding, error) {
	entry, err := c.find(id)
	if err != nil {
		return nil, err
	}
	if entry.binding == nil || entry.binding.gateway == nil || len(entry.Definition.Methods) == 0 {
		return nil, connectorcontract.ErrNotFound
	}
	status, err := entry.binding.gateway.Lookup(ctx, id)
	if err != nil {
		return nil, err
	}
	if status.State != "connected" && status.State != "disconnected" && status.State != "available" {
		return nil, connectorcontract.ErrUnavailable
	}
	return entry.binding, nil
}

func (c *Catalog) mutateMethodPermissions(ctx context.Context, id, revision string, change *connectorcontract.MethodPermissionChange) (connectorcontract.MethodPermissionSnapshot, error) {
	var empty connectorcontract.MethodPermissionSnapshot
	if len(revision) != sha256.Size*2 {
		return empty, connectorcontract.ErrInvalidInvocation
	}
	if _, err := hex.DecodeString(revision); err != nil {
		return empty, connectorcontract.ErrInvalidInvocation
	}
	if e, err := c.find(id); err == nil && e.binding != nil && e.binding.local != nil {
		return e.binding.localPermissions(ctx, revision, change)
	}
	b, err := c.permissionBinding(ctx, id)
	if err != nil {
		return empty, err
	}
	if b.sentinel == nil {
		return empty, connectorcontract.ErrPermissionDenied
	}
	select {
	case b.policyWrites <- struct{}{}:
		defer func() { <-b.policyWrites }()
	case <-ctx.Done():
		return empty, ctx.Err()
	}
	current, err := b.gateway.ReadMethodPermissions(ctx, id)
	if err != nil {
		return empty, err
	}
	if current.Revision != revision {
		return empty, connectorcontract.ErrPermissionConflict
	}
	httpMethod, body := http.MethodDelete, ""
	if change == nil {
		if !current.HasOverrides() {
			return current, nil
		}
	} else {
		method, found := current.Find(change.MethodID)
		if !found {
			return empty, connectorcontract.ErrNotFound
		}
		if method.Restricted || method.ModeSource == "" || !slices.Contains(method.ModeOptions, change.Mode) {
			return empty, connectorcontract.ErrPermissionDenied
		}
		if method.Mode == change.Mode {
			return current, nil
		}
		wire, err := json.Marshal(struct {
			Connector string            `json:"connector"`
			Methods   map[string]string `json:"methods"`
			Actor     string            `json:"actor"`
		}{id, map[string]string{change.MethodID: change.Mode}, "ui"})
		if err != nil {
			return empty, connectorcontract.ErrInvalidInvocation
		}
		httpMethod, body = http.MethodPatch, string(wire)
	}
	if err := b.sentinel.WriteMethodPermissions(ctx, id, httpMethod, body); err != nil {
		return empty, err
	}
	result, err := b.gateway.ReadMethodPermissions(ctx, id)
	if err != nil {
		return empty, connectorcontract.ErrPermissionWriteUnknown
	}
	if change == nil {
		if !result.ConfirmsReset(current) {
			return empty, connectorcontract.ErrPermissionWriteUnknown
		}
	} else {
		method, found := result.Find(change.MethodID)
		if !found || method.Mode != change.Mode || method.ModeSource != "user_override" {
			return empty, connectorcontract.ErrPermissionWriteUnknown
		}
	}
	return result, nil
}
