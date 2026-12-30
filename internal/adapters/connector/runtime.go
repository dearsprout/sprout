package connector

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/dearsprout/sprout/internal/adapters/connector/cli"
	"github.com/dearsprout/sprout/internal/adapters/connector/mail"
	"github.com/dearsprout/sprout/internal/adapters/connector/remote"
	connectorcontract "github.com/dearsprout/sprout/internal/capabilities/connector"
)

type Settings struct {
	Directory             string
	Origin                string
	Token                 string
	AppID                 string
	Executor              string
	ResponseGuardExecutor string
	DataClassAdapters     string
	SentinelOrigin        string
	SentinelToken         string
}

type packageCommand struct {
	argv                []string
	installation        string
	live                bool
	device              connectorcontract.DeviceRequest
	Connector           string            `json:"connector"`
	Binary              string            `json:"binary"`
	Service             string            `json:"service,omitempty"`
	Command             string            `json:"command"`
	Method              string            `json:"method"`
	AccountID           string            `json:"account_id,omitempty"`
	Arguments           json.RawMessage   `json:"arguments"`
	Sync                *packageSyncInput `json:"sync,omitempty"`
	DataClassExclusions []string          `json:"data_class_exclusions,omitempty"`
	permissionMode      string
	ignoreOverrides     bool
	credentialRevision  string
	mailPlan            *mail.Plan
}

type packageBinding struct {
	cli              *cli.Runtime
	local            *builtins
	pkg              Package
	gateway          *remote.Gateway
	executor         string
	responseGuard    string
	dataClassAdapter []string
	sentinel         *remote.Gateway
	policyWrites     chan struct{}
}

// LoadCatalog registers separately installed reference definitions. A gateway
// supplies live account status, and an operator-owned driver runs mapped commands.
func LoadCatalog(settings Settings) (*Catalog, error) {
	if settings.Directory == "" {
		if settings.Origin != "" || settings.Executor != "" || settings.ResponseGuardExecutor != "" ||
			strings.TrimSpace(settings.DataClassAdapters) != "" ||
			settings.SentinelOrigin != "" || settings.SentinelToken != "" {
			return nil, errors.New("connector directory is required")
		}
		return New()
	}
	packages, err := LoadPackages(settings.Directory)
	if err != nil {
		return nil, err
	}
	var gateway *remote.Gateway
	if settings.Origin != "" {
		gateway, err = remote.New(settings.Origin, settings.Token, settings.AppID)
		if err != nil {
			return nil, err
		}
	}
	if settings.SentinelToken != "" && settings.SentinelOrigin == "" {
		return nil, errors.New("Sentinel token requires a Sentinel origin")
	}
	var sentinel *remote.Gateway
	if settings.SentinelOrigin != "" {
		if gateway == nil {
			return nil, errors.New("Sentinel requires a separate connector read gateway")
		}
		sentinel, err = remote.New(settings.SentinelOrigin, settings.SentinelToken, settings.AppID)
		if err != nil {
			return nil, errors.New("invalid Sentinel origin")
		}
	}
	if settings.Executor != "" {
		if gateway == nil || !filepath.IsAbs(settings.Executor) {
			return nil, errors.New("connector driver requires an absolute path and a gateway")
		}
		info, err := os.Stat(settings.Executor)
		if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 {
			return nil, errors.New("connector driver is not executable")
		}
	}
	if err := validateResponseGuard(settings.ResponseGuardExecutor); err != nil {
		return nil, err
	}
	classAdapters, err := packageDataClassAdapters(settings.DataClassAdapters, packages)
	if err != nil {
		return nil, err
	}
	if len(classAdapters) > 0 && settings.Executor == "" {
		return nil, errors.New("reference data class adapters require a connector driver")
	}
	entries := make([]Registration, 0, len(packages))
	for _, pkg := range packages {
		if !pkg.VisibleInSettings {
			continue
		}
		binding := &packageBinding{pkg: pkg, gateway: gateway, executor: settings.Executor,
			responseGuard: settings.ResponseGuardExecutor, dataClassAdapter: classAdapters[pkg.Definition.ID], sentinel: sentinel}
		if sentinel != nil {
			binding.policyWrites = make(chan struct{}, 1)
		}
		entries = append(entries, Registration{Definition: pkg.Definition, Status: binding.status, binding: binding})
	}
	return New(entries...)
}

func (b *packageBinding) status(ctx context.Context) (Status, error) {
	if b.gateway == nil {
		return Status{}, nil
	}
	row, err := b.gateway.Lookup(ctx, b.pkg.Definition.ID)
	if errors.Is(err, connectorcontract.ErrNotFound) {
		return Status{}, nil
	}
	if err != nil {
		return Status{}, err
	}
	status := Status{Available: true}
	switch row.State {
	case "coming_soon":
		return Status{ComingSoon: true}, nil
	case "connected":
		status.RemoteConnected, status.RemoteNeedsReauth = true, row.NeedsReauth
	case "disconnected":
		status.AccountsKnown = b.pkg.Definition.SupportsMultipleAccounts
	case "available":
	default:
		return Status{}, connectorcontract.ErrUnavailable
	}
	if status.RemoteConnected && b.pkg.Definition.SupportsMultipleAccounts {
		status.Accounts, err = b.gateway.Accounts(ctx, b.pkg.Definition.ID)
		if err != nil && !errors.Is(err, connectorcontract.ErrNotFound) {
			return Status{}, err
		}
		status.AccountsKnown = err == nil
	}
	return status, nil
}

func (c *Catalog) ConnectInfo(ctx context.Context, id string) (connectorcontract.ConnectInfo, error) {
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
	if !status.Available {
		return connectorcontract.ConnectInfo{}, connectorcontract.ErrUnavailable
	}
	if status.RemoteConnected {
		return connectorcontract.ConnectInfo{}, connectorcontract.ErrApprovalRequired
	}
	body, err := entry.binding.gateway.Get(ctx, "/"+id+"/connect/info", nil)
	if err != nil {
		return connectorcontract.ConnectInfo{}, err
	}
	var info connectorcontract.ConnectInfo
	if json.Unmarshal(body, &info) != nil {
		return connectorcontract.ConnectInfo{}, connectorcontract.ErrUnavailable
	}
	if info.Action.Type != "oauth" {
		return connectorcontract.ConnectInfo{}, connectorcontract.ErrNotFound
	}
	return validOAuthInfo(info.Action.URL)
}

func validOAuthInfo(address string) (connectorcontract.ConnectInfo, error) {
	target, err := url.Parse(address)
	if err != nil || target.Scheme != "https" || target.Hostname() == "" || target.User != nil ||
		strings.ContainsAny(address, "\\ \r\n\t") {
		return connectorcontract.ConnectInfo{}, connectorcontract.ErrUnavailable
	}
	return connectorcontract.ConnectInfo{Action: connectorcontract.OAuthAction{Type: "oauth", URL: address}}, nil
}

func (c *Catalog) Callable() bool {
	if c == nil {
		return false
	}
	for _, entry := range c.entries {
		if entry.binding != nil && (entry.binding.executor != "" || entry.binding.local != nil) && len(entry.binding.pkg.Commands) != 0 {
			return true
		}
	}
	return false
}

func (c *Catalog) Commands(ctx context.Context, id string) ([]connectorcontract.Command, error) {
	entry, err := c.findVisible(ctx, id)
	if err != nil {
		return nil, err
	}
	if entry.binding == nil {
		return nil, connectorcontract.ErrNotFound
	}
	pkg := entry.binding.pkg
	result := []connectorcontract.Command{}
	for _, name := range slices.Sorted(maps.Keys(pkg.Commands)) {
		method, ok := pkg.Methods[pkg.Commands[name]]
		if !ok {
			continue
		}
		mode := method.Permission
		if mode == "allow" && method.ApprovalPolicy != "" {
			mode = "ask"
		}
		if _, err := entry.binding.responsePolicy(method); err != nil {
			mode = "deny"
		}
		command := connectorcontract.Command{Name: name, Method: method.ID, Label: method.Name, Permission: mode,
			RequiredScopes: append([]string{}, method.RequiredScopes...)}
		if entry.binding.cli != nil {
			command.BackgroundRead = method.BackgroundRead
		} else if entry.binding.local != nil {
			command.BackgroundRead = method.BackgroundRead
			command.ArgumentsPrompt = "connector/" + strings.TrimPrefix(id, "apple_")
		}
		result = append(result, command)
	}
	return result, nil
}

func (b *packageBinding) searchText() string { return strings.Join(b.pkg.Aliases, " ") }
