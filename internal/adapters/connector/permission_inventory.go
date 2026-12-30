package connector

import (
	"context"
	"strings"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/connector/remote"
	connectorcontract "github.com/dearsprout/sprout/internal/capabilities/connector"
	"golang.org/x/sync/errgroup"
)

// MethodPermissionInventory uses the same daemon reads as the method editor.
// It never resolves OAuth accounts or requests scopes from a provider.
func (c *Catalog) MethodPermissionInventory(ctx context.Context) (connectorcontract.MethodPermissionInventory, error) {
	var inventory connectorcontract.MethodPermissionInventory
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	directories := make(map[*remote.Gateway]map[string]remote.ConnectorRow)
	entries := c.visibleEntries(ctx)
	owners := make([]connectorcontract.MethodPermissionOwner, len(entries))
	group, readCtx := errgroup.WithContext(ctx)
	group.SetLimit(4)
	for i, entry := range entries {
		if readCtx.Err() != nil {
			break
		}
		binding := entry.binding
		id := entry.Definition.ID
		if binding != nil && binding.local != nil {
			inventory.Available = true
			group.Go(func() error {
				owner, err := binding.methodPermissionOwner(readCtx, id)
				owners[i] = owner
				return err
			})
			continue
		}
		if binding == nil || binding.gateway == nil || len(entry.Definition.Methods) == 0 {
			continue
		}
		if strings.HasPrefix(id, "local.") || id == "stripe-link" || id == "shop-pay" {
			continue
		}
		inventory.Available = true
		gateway := binding.gateway
		directory, loaded := directories[gateway]
		if !loaded {
			rows, err := gateway.ConnectorRows(readCtx)
			if err != nil {
				cancel()
				_ = group.Wait()
				return connectorcontract.MethodPermissionInventory{}, err
			}
			directory = make(map[string]remote.ConnectorRow, len(rows))
			for _, row := range rows {
				directory[row.ID] = row
			}
			directories[gateway] = directory
		}
		row, found := directory[id]
		if !found || row.State == "coming_soon" {
			continue
		}
		if row.State != "connected" && row.State != "disconnected" && row.State != "available" {
			cancel()
			_ = group.Wait()
			return connectorcontract.MethodPermissionInventory{}, connectorcontract.ErrUnavailable
		}
		if row.State != "connected" && entry.Definition.ManagementKind != connectorcontract.PolicyOnly {
			continue
		}
		group.Go(func() error {
			if readCtx.Err() != nil {
				return readCtx.Err()
			}
			owner, err := binding.methodPermissionOwner(readCtx, id)
			if err == nil {
				owners[i] = owner
			}
			return err
		})
	}
	if err := group.Wait(); err != nil {
		return connectorcontract.MethodPermissionInventory{}, err
	}
	if err := ctx.Err(); err != nil {
		return connectorcontract.MethodPermissionInventory{}, err
	}
	for _, owner := range owners {
		if owner.ID != "" {
			inventory.Owners = append(inventory.Owners, owner)
		}
	}
	return inventory, nil
}

func (b *packageBinding) methodPermissionOwner(ctx context.Context, id string) (connectorcontract.MethodPermissionOwner, error) {
	var snapshot connectorcontract.MethodPermissionSnapshot
	var err error
	if b.local != nil {
		snapshot, err = b.localPermissions(ctx, "", nil)
	} else {
		snapshot, err = b.gateway.ReadMethodPermissions(ctx, id)
	}
	if err != nil {
		return connectorcontract.MethodPermissionOwner{}, err
	}
	owner := connectorcontract.MethodPermissionOwner{ID: id, Title: b.pkg.Definition.Name}
	for _, section := range snapshot.Sections {
		for _, group := range section.Groups {
			for _, method := range group.Methods {
				if method.ModeSource == "user_override" {
					owner.Overrides++
				}
				owner.Editable = owner.Editable || !method.Restricted && len(method.ModeOptions) > 0
			}
		}
	}
	owner.Editable = (b.sentinel != nil || b.local != nil) && (owner.Editable || owner.Overrides > 0)
	return owner, nil
}
