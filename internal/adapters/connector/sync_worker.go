package connector

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/connector/internal/manifest"
	"github.com/dearsprout/sprout/internal/adapters/connector/remote"
	connectorcontract "github.com/dearsprout/sprout/internal/capabilities/connector"
)

type SyncTarget struct {
	ConnectorID string            `json:"connectorId"`
	AccountID   string            `json:"accountId"`
	Generation  int64             `json:"generation"`
	Commands    map[string]string `json:"commands"`
}

type packageSyncInput struct {
	FetchKind   string `json:"fetch_kind"`
	Generation  int64  `json:"generation"`
	ScheduledAt string `json:"scheduled_at"`
	Cursor      string `json:"cursor"`
}

func ParseSyncTargets(raw string) ([]SyncTarget, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.DisallowUnknownFields()
	var targets []SyncTarget
	var trailing json.RawMessage
	if len(raw) > 64<<10 || decoder.Decode(&targets) != nil || targets == nil || len(targets) > 32 ||
		!errors.Is(decoder.Decode(&trailing), io.EOF) {
		return nil, errors.New("SPROUT_CONNECTOR_SYNC_ACCOUNTS must contain a connector account array")
	}
	seen := map[[2]string]bool{}
	for _, target := range targets {
		key := [2]string{target.ConnectorID, target.AccountID}
		if !manifest.ValidID.MatchString(target.ConnectorID) || !manifest.ValidID.MatchString(target.AccountID) ||
			target.Generation <= 0 || len(target.Commands) == 0 || seen[key] {
			return nil, errors.New("invalid or duplicate connector sync account")
		}
		seen[key] = true
	}
	return targets, nil
}

// SyncJob resolves only declared read methods and checks every operator
// command against the installed manifest before a job can be persisted.
func (c *Catalog) SyncJob(target SyncTarget) (connectorcontract.SyncJob, error) {
	entry, err := c.find(target.ConnectorID)
	if err != nil || entry.binding == nil || entry.binding.executor == "" || entry.binding.gateway == nil ||
		entry.Definition.ManagementKind != connectorcontract.Auth || !manifest.ValidID.MatchString(target.AccountID) || target.Generation <= 0 {
		return connectorcontract.SyncJob{}, connectorcontract.ErrUnavailable
	}
	pkg := entry.binding.pkg
	if pkg.Sync == nil || len(pkg.Sync.ReadMethods) == 0 || len(pkg.Sync.ReadMethods) != len(target.Commands) {
		return connectorcontract.SyncJob{}, connectorcontract.ErrPermissionDenied
	}
	methods, err := pkg.syncReadMethods()
	if err != nil {
		return connectorcontract.SyncJob{}, err
	}
	for _, method := range methods {
		command := target.Commands[method.ID]
		if command == "" || pkg.Commands[command] != method.ID {
			return connectorcontract.SyncJob{}, fmt.Errorf("invalid sync command for %q: %w", method.ID, connectorcontract.ErrPermissionDenied)
		}
	}
	guards := make(map[string]string)
	dataClasses := make(map[string]map[string]string)
	for _, method := range methods {
		if err := entry.binding.checkSyncResponsePolicy(method); err != nil {
			return connectorcontract.SyncJob{}, err
		}
		if method.ResponseGuard == verificationCodeGuard {
			guards[method.ID] = method.ResponseGuard
		}
		if len(method.DataClasses) != 0 {
			dataClasses[method.ID] = pkg.methodDataClasses(method)
		}
	}
	// The input is a struct of strings, integers and string maps. JSON gives a
	// stable map key order and cannot fail to encode these fields.
	// Missing and disabled guards are equivalent. Only enabled guards add
	// their protected observation methods to the digest.
	wire, _ := json.Marshal(struct {
		Target         SyncTarget
		Sync           *Sync
		Methods        []ManifestMethod
		Binary         string
		Service        string
		ResponseGuards map[string]string            `json:",omitempty"`
		DataClasses    map[string]map[string]string `json:",omitempty"`
	}{target, pkg.Sync, methods, pkg.Executable, pkg.CLIService, guards, dataClasses})
	digest := sha256.Sum256(wire)
	return connectorcontract.SyncJob{
		ConnectorID: target.ConnectorID, AccountID: target.AccountID, FetchKind: pkg.Sync.FetchKind,
		Generation: target.Generation, Plan: hex.EncodeToString(digest[:]),
		Cadence: time.Duration(pkg.Sync.CadenceMinutes) * time.Minute, Methods: slices.Clone(pkg.Sync.ReadMethods),
	}, nil
}

func (b *packageBinding) checkSyncResponsePolicy(method ManifestMethod) error {
	return method.checkSyncResponsePolicy(b.responseGuard != "", b.checkDataClassAdapter(method) == nil)
}

// ReadSyncPage checks the live account and permission again for this
// exact read, then calls the same configured driver as interactive invocation.
func (c *Catalog) ReadSyncPage(ctx context.Context, target SyncTarget, scheduledAt time.Time, methodID, cursor string) (connectorcontract.SyncPage, error) {
	entry, err := c.find(target.ConnectorID)
	if err != nil || entry.binding == nil || entry.binding.executor == "" || entry.binding.gateway == nil {
		return connectorcontract.SyncPage{}, connectorcontract.ErrUnavailable
	}
	binding := entry.binding
	pkg := binding.pkg
	method := pkg.Methods[methodID]
	command := target.Commands[methodID]
	if pkg.Sync == nil || !slices.Contains(pkg.Sync.ReadMethods, methodID) || command == "" || pkg.Commands[command] != methodID || method.ID != methodID ||
		method.Section != "read" || method.Permission != "allow" || method.ApprovalPolicy != "" {
		return connectorcontract.SyncPage{}, connectorcontract.ErrPermissionDenied
	}
	if err := binding.checkSyncResponsePolicy(method); err != nil {
		return connectorcontract.SyncPage{}, err
	}
	authorization, err := c.AuthorizeSyncRead(ctx, target, methodID)
	if err != nil {
		return connectorcontract.SyncPage{}, err
	}
	input := packageCommand{
		Connector: target.ConnectorID, Binary: pkg.Executable, Service: pkg.CLIService, Command: command,
		Method: methodID, AccountID: target.AccountID, Arguments: json.RawMessage(`{}`),
		DataClassExclusions: authorization.DataClassExclusions,
		Sync: &packageSyncInput{FetchKind: pkg.Sync.FetchKind, Generation: target.Generation,
			ScheduledAt: scheduledAt.UTC().Format(time.RFC3339Nano), Cursor: cursor},
	}
	response, err := binding.run(ctx, input)
	if err != nil {
		if errors.Is(err, connectorcontract.ErrResponseWithheld) {
			return connectorcontract.SyncPage{}, connectorcontract.ErrInvocationUnknown
		}
		return connectorcontract.SyncPage{}, err
	}
	page, err := remote.ReadSyncReceipt(response, cursor)
	if err != nil {
		return connectorcontract.SyncPage{}, err
	}
	if method.ResponseGuard == verificationCodeGuard && len(page.Observations) != 0 {
		page, err = binding.protectSyncPage(ctx, input, page)
		if err != nil {
			return connectorcontract.SyncPage{}, err
		}
	}
	current, err := c.AuthorizeSyncRead(ctx, target, methodID)
	if err != nil || current.Digest() != authorization.Digest() {
		return connectorcontract.SyncPage{}, connectorcontract.ErrInvocationUnknown
	}
	page.Authorization = &authorization
	return page, nil
}

func (b *packageBinding) protectSyncPage(ctx context.Context, input packageCommand, page connectorcontract.SyncPage) (connectorcontract.SyncPage, error) {
	raw, err := json.Marshal(page.Observations)
	if err != nil {
		return connectorcontract.SyncPage{}, connectorcontract.ErrInvocationUnknown
	}
	input.Sync = nil
	protected, err := b.protectResult(ctx, input, raw)
	if err != nil {
		return connectorcontract.SyncPage{}, connectorcontract.ErrInvocationUnknown
	}
	return remote.ProtectedPage(page, protected)
}
