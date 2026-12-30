// Package connector projects an instance's connector definitions and authorization snapshots.
package connector

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/connector/internal/manifest"
	connectorcontract "github.com/dearsprout/sprout/internal/capabilities/connector"
)

type Status struct {
	Installation       *connectorcontract.Installation
	lastSyncedAt       *time.Time
	Available          bool
	ComingSoon         bool
	Accounts           []connectorcontract.LinkedAccount
	AccountsKnown      bool
	Policy             connectorcontract.ScopeSet
	RemoteConnected    bool
	RemoteNeedsReauth  bool
	UnavailableReason  string
	credentialRevision string
}

type Registration struct {
	Definition connectorcontract.Definition
	// Status is a concurrent-safe reader of a published snapshot. Account IDs
	// must be local, opaque identifiers and names must be safe to display.
	Status  func(context.Context) (Status, error)
	binding *packageBinding
	icons   *connectorIcons
	device  bool
}

// Catalog is immutable after construction. Its zero value is an empty catalog.
type Catalog struct {
	local          *builtins
	entries        []Registration
	withoutDevices []Registration
}

func New(entries ...Registration) (*Catalog, error) {
	result := &Catalog{entries: slices.Clone(entries)}
	slices.SortFunc(result.entries, compareID)
	categoryTitles := make(map[string]string)
	for i := range result.entries {
		entry := &result.entries[i]
		d := entry.Definition
		if !manifest.ValidID.MatchString(d.ID) || strings.TrimSpace(d.Name) == "" || entry.Status == nil {
			return nil, errors.New("invalid connector registration")
		}
		if i > 0 && result.entries[i-1].Definition.ID == d.ID {
			return nil, fmt.Errorf("duplicate connector %q", d.ID)
		}
		if d.ManagementKind != connectorcontract.Auth && (d.ManagementKind != connectorcontract.PolicyOnly || d.SupportsMultipleAccounts) {
			return nil, fmt.Errorf("invalid management kind for connector %q", d.ID)
		}
		if category := d.Category; category != nil {
			if !manifest.ValidID.MatchString(category.ID) || strings.TrimSpace(category.Title) == "" {
				return nil, fmt.Errorf("invalid category for connector %q", d.ID)
			}
			if title, found := categoryTitles[category.ID]; found && title != category.Title {
				return nil, fmt.Errorf("conflicting titles for connector category %q", category.ID)
			}
			categoryTitles[category.ID] = category.Title
		}
		seen := make(map[string]bool, len(d.Methods))
		for _, method := range d.Methods {
			if !manifest.ValidID.MatchString(method.ID) || strings.TrimSpace(method.Name) == "" || seen[method.ID] {
				return nil, fmt.Errorf("invalid method in connector %q", d.ID)
			}
			seen[method.ID] = true
			for _, scope := range method.RequiredScopes {
				if scope == "" || strings.TrimSpace(scope) != scope {
					return nil, fmt.Errorf("invalid scope in connector %q", d.ID)
				}
			}
		}
		entry.Definition = copyDefinition(d)
		entry.icons = newConnectorIcons(d)
	}
	result.withoutDevices = slices.DeleteFunc(slices.Clone(result.entries), func(r Registration) bool { return r.device })
	return result, nil
}

func copyDefinition(d connectorcontract.Definition) connectorcontract.Definition {
	if d.Category != nil {
		category := *d.Category
		d.Category = &category
	}
	d.Methods = append([]connectorcontract.Method{}, d.Methods...)
	for i := range d.Methods {
		d.Methods[i].RequiredScopes = append([]string{}, d.Methods[i].RequiredScopes...)
	}
	return d
}

func compareID(a, b Registration) int {
	return strings.Compare(a.Definition.ID, b.Definition.ID)
}

func (c *Catalog) find(id string) (Registration, error) {
	i, ok := slices.BinarySearchFunc(c.entries, Registration{Definition: connectorcontract.Definition{ID: id}}, compareID)
	if !ok {
		return Registration{}, connectorcontract.ErrNotFound
	}
	return c.entries[i], nil
}

// Device visibility follows registration, independently of online state and permissions.
func (c *Catalog) deviceAccess(ctx context.Context) error {
	ok, err := c.local.store.HasIOSInstallation(ctx)
	if err != nil {
		return connectorcontract.ErrUnavailable
	}
	if !ok {
		return connectorcontract.ErrNoIPhone
	}
	return nil
}

func (c *Catalog) HasDeviceConnectors(ctx context.Context) bool {
	return len(c.withoutDevices) < len(c.entries) && c.deviceAccess(ctx) == nil
}

func (c *Catalog) visibleEntries(ctx context.Context) []Registration {
	return c.entriesFor(c.HasDeviceConnectors(ctx))
}

func (c *Catalog) entriesFor(hasPhone bool) []Registration {
	if !hasPhone {
		return c.withoutDevices
	}
	return c.entries
}

func (c *Catalog) findVisible(ctx context.Context, id string) (Registration, error) {
	entry, err := c.find(id)
	if err == nil && entry.device {
		err = c.deviceAccess(ctx)
	}
	return entry, err
}

// Search returns matching definitions. Only host-owned descriptions may enter
// system guidance. Registered external packages remain searchable as tool data.
func (c *Catalog) Search(ctx context.Context, query string, localOnly bool) []connectorcontract.Match {
	query = strings.ToLower(strings.TrimSpace(query))
	var matches []connectorcontract.Match
	for _, item := range c.visibleEntries(ctx) {
		b := item.binding
		if localOnly && (b == nil || b.local == nil || len(b.pkg.Commands) == 0) {
			continue
		}
		d := item.Definition
		search := d.ID + " " + d.Name + " " + d.Description
		if b != nil {
			search += " " + b.searchText()
		}
		if strings.Contains(strings.ToLower(search), query) {
			matches = append(matches, connectorcontract.Match{Definition: copyDefinition(d), Read: item.get})
		}
	}
	return matches
}

func (c *Catalog) List(ctx context.Context) ([]connectorcontract.Entry, error) {
	entries := c.visibleEntries(ctx)
	results := make([]connectorcontract.Entry, 0, len(entries))
	for _, entry := range entries {
		item, err := entry.get(ctx)
		if err != nil {
			return nil, err
		}
		results = append(results, item)
	}
	return results, nil
}

func (c *Catalog) Get(ctx context.Context, id string) (connectorcontract.Entry, error) {
	entry, err := c.findVisible(ctx, id)
	if err != nil {
		return connectorcontract.Entry{}, err
	}
	return entry.get(ctx)
}

func (entry Registration) get(ctx context.Context) (connectorcontract.Entry, error) {
	status, err := entry.read(ctx)
	if err != nil {
		return connectorcontract.Entry{}, err
	}
	return entry.project(status), nil
}

func (c *Catalog) Accounts(ctx context.Context, id string) ([]connectorcontract.Account, error) {
	rows, _, err := c.AccountSnapshot(ctx, id)
	return rows, err
}

func (c *Catalog) HasLiveGateway() bool {
	return slices.ContainsFunc(c.entries, func(entry Registration) bool {
		return entry.binding != nil && (entry.binding.gateway != nil || entry.binding.local != nil)
	})
}

// AccountSnapshot reports whether the result reflects a known gateway state.
func (c *Catalog) AccountSnapshot(ctx context.Context, id string) ([]connectorcontract.Account, bool, error) {
	entry, err := c.find(id)
	if err != nil || !entry.Definition.SupportsMultipleAccounts {
		return nil, false, connectorcontract.ErrNotFound
	}
	status, err := entry.read(ctx)
	if err != nil {
		return nil, false, err
	}
	accounts := make([]connectorcontract.Account, 0, len(status.Accounts))
	for _, account := range status.Accounts {
		accounts = append(accounts, account.Account)
	}
	slices.SortFunc(accounts, func(a, b connectorcontract.Account) int { return strings.Compare(a.ID, b.ID) })
	known := entry.binding != nil && entry.binding.gateway != nil && status.Available && status.AccountsKnown
	return accounts, known, nil
}

func (c *Catalog) ScopeStatus(ctx context.Context, id, methodID, accountID string) (connectorcontract.Access, error) {
	entry, err := c.find(id)
	if err != nil {
		return connectorcontract.Access{}, err
	}
	index := slices.IndexFunc(entry.Definition.Methods, func(m connectorcontract.Method) bool { return m.ID == methodID })
	if index < 0 || entry.Definition.ManagementKind == connectorcontract.PolicyOnly && accountID != "" {
		return connectorcontract.Access{}, connectorcontract.ErrNotFound
	}
	if accountID != "" && !manifest.ValidID.MatchString(accountID) {
		return connectorcontract.Access{}, connectorcontract.ErrNotFound
	}
	if entry.binding != nil && entry.binding.gateway != nil {
		if accountID != "" && entry.Definition.SupportsMultipleAccounts {
			status, err := entry.read(ctx)
			if err != nil {
				return connectorcontract.Access{}, err
			}
			if _, ok := selectAccount(status.Accounts, accountID); !ok {
				return connectorcontract.Access{}, connectorcontract.ErrNotFound
			}
		}
		return entry.binding.gateway.Access(ctx, id, entry.Definition.Methods[index], accountID)
	}
	status, err := entry.read(ctx)
	if err != nil {
		return connectorcontract.Access{}, err
	}
	result := connectorcontract.Access{
		Status: connectorcontract.Unknown, RequiredScopes: append([]string{}, entry.Definition.Methods[index].RequiredScopes...),
	}
	if entry.binding != nil && entry.binding.local != nil {
		result.Status = connectorcontract.Missing
		if status.RemoteConnected && !status.RemoteNeedsReauth {
			result.Status = connectorcontract.Granted
		}
		result.GrantedScopes = &[]string{}
		return result, nil
	}
	grants := status.Policy
	if entry.Definition.ManagementKind == connectorcontract.Auth {
		account, ok := selectAccount(status.Accounts, accountID)
		if accountID != "" && !ok {
			return connectorcontract.Access{}, connectorcontract.ErrNotFound
		}
		if ok {
			result.AccountID, grants = account.ID, account.Grants
		} else if len(status.Accounts) == 0 && status.Available {
			result.Status = connectorcontract.Missing
			result.GrantedScopes = &[]string{}
			return result, nil
		}
	}
	if grants.Known {
		granted := []string{}
		for _, scope := range result.RequiredScopes {
			if slices.Contains(grants.Scopes, scope) {
				granted = append(granted, scope)
			}
		}
		result.Status = connectorcontract.Missing
		if len(granted) == len(result.RequiredScopes) {
			result.Status = connectorcontract.Granted
		}
		result.GrantedScopes = &granted
	}
	return result, nil
}

func selectAccount(accounts []connectorcontract.LinkedAccount, id string) (connectorcontract.LinkedAccount, bool) {
	for _, account := range accounts {
		if id != "" && account.ID == id || id == "" && (account.IsDefault || len(accounts) == 1) {
			return account, true
		}
	}
	return connectorcontract.LinkedAccount{}, false
}

func (r Registration) read(ctx context.Context) (Status, error) {
	if err := ctx.Err(); err != nil {
		return Status{}, err
	}
	s, err := r.Status(ctx)
	if ctx.Err() != nil {
		return Status{}, ctx.Err()
	}
	switch {
	case err != nil, s.ComingSoon && (s.Available || len(s.Accounts) != 0 || s.Policy.Known),
		r.Definition.ManagementKind == connectorcontract.PolicyOnly && len(s.Accounts) != 0,
		r.Definition.ManagementKind == connectorcontract.Auth && s.Policy.Known,
		!r.Definition.SupportsMultipleAccounts && len(s.Accounts) > 1:
		return Status{}, connectorcontract.ErrUnavailable
	}
	accounts := make(map[string]bool, len(s.Accounts))
	hasDefault := false
	for _, a := range s.Accounts {
		if !manifest.ValidID.MatchString(a.ID) || strings.TrimSpace(a.Name) == "" || accounts[a.ID] || a.IsDefault && hasDefault {
			return Status{}, connectorcontract.ErrUnavailable
		}
		accounts[a.ID] = true
		hasDefault = hasDefault || a.IsDefault
	}
	return s, nil
}

func (r Registration) project(s Status) connectorcontract.Entry {
	result := connectorcontract.Entry{
		Connection: connectorcontract.Connection{Type: "oauth"},
		Definition: copyDefinition(r.Definition), Icon: r.iconURLs(), State: connectorcontract.Disconnected, Available: s.Available, AllowedActions: []string{},
	}
	if !s.Available {
		result.UnavailableReason = "unavailable"
		if s.UnavailableReason != "" {
			result.UnavailableReason = s.UnavailableReason
		}
	}
	switch {
	case s.ComingSoon:
		result.State, result.UnavailableReason = connectorcontract.ComingSoon, "coming_soon"
	case r.Definition.ManagementKind == connectorcontract.PolicyOnly && s.Available, len(s.Accounts) > 0, s.RemoteConnected:
		result.State = connectorcontract.Connected
	}
	result.NeedsReauth = s.RemoteNeedsReauth
	if r.binding != nil && r.binding.local != nil {
		result.Connection = r.binding.connection(s)
		result.LastSyncedAt = s.lastSyncedAt
		result.AllowedActions = []string{"method_permissions", "edit_method_permissions"}
		if s.Available {
			if !s.RemoteConnected || s.RemoteNeedsReauth {
				result.AllowedActions = append(result.AllowedActions, "connect")
			}
			if s.RemoteConnected || r.binding.cli != nil && s.RemoteNeedsReauth {
				result.AllowedActions = append(result.AllowedActions, "disconnect")
			}
			if s.RemoteConnected && !s.RemoteNeedsReauth {
				result.AllowedActions = append(result.AllowedActions, "call")
			}
		}
	}
	if !s.Available && s.Installation != nil {
		result.Installation = s.Installation
		if s.Installation.State != "installing" {
			result.AllowedActions = append(result.AllowedActions, "install")
		}
	}
	if r.binding != nil && r.binding.gateway != nil && s.Available {
		if len(r.Definition.Methods) > 0 {
			result.AllowedActions = append(result.AllowedActions, "method_permissions")
			if r.binding.sentinel != nil {
				result.AllowedActions = append(result.AllowedActions, "edit_method_permissions")
			}
		}
		if r.Definition.ManagementKind == connectorcontract.Auth && !s.RemoteConnected {
			result.AllowedActions = append(result.AllowedActions, "connect")
		}
		if r.Definition.ManagementKind == connectorcontract.Auth && s.RemoteConnected && len(r.Definition.Methods) > 0 {
			result.AllowedActions = append(result.AllowedActions, "grant_scope")
		}
		if r.Definition.ManagementKind == connectorcontract.Auth && s.RemoteConnected {
			if r.Definition.SupportsMultipleAccounts {
				result.AllowedActions = append(result.AllowedActions, "add_account")
				if s.AccountsKnown && len(s.Accounts) > 0 {
					result.AllowedActions = append(result.AllowedActions, "unlink")
				}
			} else {
				result.AllowedActions = append(result.AllowedActions, "disconnect")
			}
		}
		if r.binding.executor != "" && len(r.binding.pkg.Commands) > 0 {
			result.AllowedActions = append(result.AllowedActions, "call")
		}
	}
	for _, a := range s.Accounts {
		result.NeedsReauth = result.NeedsReauth || a.NeedsReauth
	}
	if r.binding != nil && r.binding.gateway != nil && s.Available && s.RemoteConnected &&
		r.Definition.ManagementKind == connectorcontract.Auth && result.NeedsReauth {
		result.AllowedActions = append(result.AllowedActions, "reconnect")
	}
	return result
}
