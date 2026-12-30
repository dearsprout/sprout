package connector

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/dearsprout/sprout/internal/adapters/connector/internal/manifest"
	connectorcontract "github.com/dearsprout/sprout/internal/capabilities/connector"
)

func (c *Catalog) AddAccount(ctx context.Context, id string) (connectorcontract.ConnectInfo, error) {
	entry, err := c.packageAccountConnector(id, true)
	if err != nil {
		return connectorcontract.ConnectInfo{}, err
	}
	if _, err := entry.readConnectedAccount(ctx); err != nil {
		return connectorcontract.ConnectInfo{}, err
	}
	// The gateway accepts optional client capabilities in the query. This
	// client only supports the existing OAuth redirect, with no form claims.
	raw, err := entry.binding.gateway.Request(ctx, http.MethodPost, "/"+id+"/accounts/link", nil, "")
	if err != nil {
		return connectorcontract.ConnectInfo{}, err
	}
	var response struct {
		LinkURL string                         `json:"link_url"`
		Action  *connectorcontract.OAuthAction `json:"action"`
	}
	if json.Unmarshal(raw, &response) != nil {
		return connectorcontract.ConnectInfo{}, connectorcontract.ErrUnavailable
	}
	address := response.LinkURL
	if action := response.Action; action != nil {
		if action.Type != "oauth" || address != "" && address != action.URL {
			return connectorcontract.ConnectInfo{}, connectorcontract.ErrUnavailable
		}
		address = action.URL
	}
	return validOAuthInfo(address)
}

func (c *Catalog) Disconnect(ctx context.Context, id string) (connectorcontract.DisconnectResult, error) {
	if e, err := c.find(id); err == nil && e.binding != nil && e.binding.local != nil {
		if err := e.binding.disconnect(ctx); err != nil {
			return connectorcontract.DisconnectResult{}, err
		}
		return connectorcontract.DisconnectResult{OK: true, ID: id, Disconnected: true}, nil
	}
	entry, err := c.packageAccountConnector(id, false)
	if err != nil {
		return connectorcontract.DisconnectResult{}, err
	}
	if _, err := entry.readConnectedAccount(ctx); err != nil {
		return connectorcontract.DisconnectResult{}, err
	}
	// No session routing key is forwarded. Sprout session IDs do not identify
	// chat sessions in the gateway.
	gate := entry.binding.gateway
	raw, err := gate.Request(ctx, http.MethodPost, "/"+id+"/disconnect", nil, "{}")
	gate.InvalidateDirectory()
	if err != nil {
		return connectorcontract.DisconnectResult{}, err
	}
	var response struct {
		OK           *bool  `json:"ok"`
		ID           string `json:"id"`
		Disconnected *bool  `json:"disconnected"`
	}
	if json.Unmarshal(raw, &response) != nil || response.OK == nil || response.ID != id || response.Disconnected == nil {
		return connectorcontract.DisconnectResult{}, connectorcontract.ErrUnavailable
	}
	return connectorcontract.DisconnectResult{OK: *response.OK, ID: response.ID, Disconnected: *response.Disconnected}, nil
}

func (c *Catalog) Unlink(ctx context.Context, id, accountID string) (connectorcontract.UnlinkResult, error) {
	entry, err := c.packageAccountConnector(id, true)
	if err != nil {
		return connectorcontract.UnlinkResult{}, err
	}
	if !manifest.ValidID.MatchString(accountID) {
		return connectorcontract.UnlinkResult{}, connectorcontract.ErrNotFound
	}
	status, err := entry.readConnectedAccount(ctx)
	if err != nil {
		return connectorcontract.UnlinkResult{}, err
	}
	if !status.AccountsKnown {
		return connectorcontract.UnlinkResult{}, connectorcontract.ErrUnavailable
	}
	if _, owned := selectAccount(status.Accounts, accountID); !owned {
		return connectorcontract.UnlinkResult{}, connectorcontract.ErrNotFound
	}
	gate := entry.binding.gateway
	raw, err := gate.Request(ctx, http.MethodPost, "/"+id+"/accounts/"+accountID+"/unlink", nil, "")
	gate.InvalidateDirectory()
	if err != nil {
		return connectorcontract.UnlinkResult{}, err
	}
	var response struct {
		Unlinked *bool `json:"unlinked"`
	}
	if json.Unmarshal(raw, &response) != nil || response.Unlinked == nil {
		return connectorcontract.UnlinkResult{}, connectorcontract.ErrUnavailable
	}
	return connectorcontract.UnlinkResult{Unlinked: *response.Unlinked}, nil
}

func (c *Catalog) packageAccountConnector(id string, multiple bool) (Registration, error) {
	entry, err := c.find(id)
	if err != nil {
		return Registration{}, err
	}
	if entry.binding == nil || entry.binding.gateway == nil || entry.Definition.ManagementKind != connectorcontract.Auth ||
		entry.Definition.SupportsMultipleAccounts != multiple {
		return Registration{}, connectorcontract.ErrNotFound
	}
	return entry, nil
}

func (r Registration) readConnectedAccount(ctx context.Context) (Status, error) {
	status, err := r.read(ctx)
	if err != nil {
		return Status{}, err
	}
	if !status.Available || !status.RemoteConnected {
		return Status{}, connectorcontract.ErrUnavailable
	}
	return status, nil
}
