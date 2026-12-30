package connector

import (
	"context"
	"encoding/json"
	"net/http"

	connectorcontract "github.com/dearsprout/sprout/internal/capabilities/connector"
)

func (c *Catalog) ScopeLink(ctx context.Context, id, methodID, accountID string) (connectorcontract.ConnectInfo, error) {
	entry, err := c.find(id)
	if err != nil {
		return connectorcontract.ConnectInfo{}, err
	}
	if entry.binding == nil || entry.binding.gateway == nil || entry.Definition.ManagementKind != connectorcontract.Auth {
		return connectorcontract.ConnectInfo{}, connectorcontract.ErrNotFound
	}
	if _, ok := entry.binding.pkg.Methods[methodID]; !ok {
		return connectorcontract.ConnectInfo{}, connectorcontract.ErrNotFound
	}
	status, err := entry.read(ctx)
	if err != nil {
		return connectorcontract.ConnectInfo{}, err
	}
	if !status.Available || !status.RemoteConnected {
		return connectorcontract.ConnectInfo{}, connectorcontract.ErrUnavailable
	}
	if entry.Definition.SupportsMultipleAccounts {
		account, ok := selectAccount(status.Accounts, accountID)
		if !ok {
			return connectorcontract.ConnectInfo{}, connectorcontract.ErrNotFound
		}
		if account.NeedsReauth {
			return connectorcontract.ConnectInfo{}, connectorcontract.ErrApprovalRequired
		}
		accountID = account.ID
	} else if accountID != "" {
		return connectorcontract.ConnectInfo{}, connectorcontract.ErrNotFound
	} else if status.RemoteNeedsReauth {
		return connectorcontract.ConnectInfo{}, connectorcontract.ErrApprovalRequired
	}
	body, err := json.Marshal(struct {
		AccountID string `json:"account_id,omitempty"`
	}{accountID})
	if err != nil {
		return connectorcontract.ConnectInfo{}, connectorcontract.ErrUnavailable
	}
	raw, err := entry.binding.gateway.Request(ctx, http.MethodPost, "/"+id+"/scopes/"+methodID+"/link", nil, string(body))
	if err != nil {
		return connectorcontract.ConnectInfo{}, err
	}
	return packageOAuthLink(raw)
}

func (c *Catalog) Reconnect(ctx context.Context, id, accountID string) (connectorcontract.ConnectInfo, error) {
	entry, err := c.find(id)
	if err != nil {
		return connectorcontract.ConnectInfo{}, err
	}
	if entry.binding == nil || entry.binding.gateway == nil || entry.Definition.ManagementKind != connectorcontract.Auth {
		return connectorcontract.ConnectInfo{}, connectorcontract.ErrNotFound
	}
	status, err := entry.read(ctx)
	if err != nil {
		return connectorcontract.ConnectInfo{}, err
	}
	if !status.Available || !status.RemoteConnected {
		return connectorcontract.ConnectInfo{}, connectorcontract.ErrUnavailable
	}
	path := "/" + id
	needsReauth := status.RemoteNeedsReauth
	if entry.Definition.SupportsMultipleAccounts {
		if accountID == "" {
			return connectorcontract.ConnectInfo{}, connectorcontract.ErrNotFound
		}
		account, ok := selectAccount(status.Accounts, accountID)
		if !ok {
			return connectorcontract.ConnectInfo{}, connectorcontract.ErrNotFound
		}
		needsReauth = account.NeedsReauth
		path += "/accounts/" + account.ID
	} else if accountID != "" {
		return connectorcontract.ConnectInfo{}, connectorcontract.ErrNotFound
	}
	if !needsReauth {
		return connectorcontract.ConnectInfo{}, connectorcontract.ErrApprovalRequired
	}
	raw, err := entry.binding.gateway.Request(ctx, http.MethodPost, path+"/reconnect", nil, "{}")
	if err != nil {
		return connectorcontract.ConnectInfo{}, err
	}
	return packageOAuthLink(raw)
}

func packageOAuthLink(raw json.RawMessage) (connectorcontract.ConnectInfo, error) {
	var signedLink struct {
		URL string `json:"link_url"`
	}
	if json.Unmarshal(raw, &signedLink) != nil {
		return connectorcontract.ConnectInfo{}, connectorcontract.ErrUnavailable
	}
	return validOAuthInfo(signedLink.URL)
}
