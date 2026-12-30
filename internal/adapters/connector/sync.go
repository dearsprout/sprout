package connector

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/connector/internal/manifest"
	connectorcontract "github.com/dearsprout/sprout/internal/capabilities/connector"
)

// Sync is the sync declaration from connector.yaml. Its presence alone
// does not enable background reads for any account.
type Sync struct {
	FetchKind      string   `yaml:"fetch_kind"`
	CadenceMinutes int64    `yaml:"cadence_minutes"`
	ReadMethods    []string `yaml:"read_methods"`
	ContentHints   []string `yaml:"content_hints"`
}

// SyncSchedule pairs a persisted per-account schedule with the current
// accounts and method authorization snapshot supplied by the caller.
type SyncSchedule struct {
	AccountID    string
	Enabled      bool
	NextDueAt    time.Time
	Account      connectorcontract.Account
	MethodAccess map[string]connectorcontract.Access
}

// SyncRequest is a candidate read batch. A worker must claim ScheduledFor
// durably by connector, fetch kind and account, then recheck access to execute.
type SyncRequest struct {
	ConnectorID  string
	FetchKind    string
	AccountID    string
	ScheduledFor time.Time
	Cadence      time.Duration
	ReadMethods  []string
}

func (s Sync) validate() error {
	const maxMinutes = int64((1<<63 - 1) / time.Minute)
	if !manifest.ValidID.MatchString(s.FetchKind) || s.CadenceMinutes <= 0 || s.CadenceMinutes > maxMinutes || s.ReadMethods == nil {
		return errors.New("invalid sync declaration")
	}
	methods := make(map[string]bool, len(s.ReadMethods))
	for _, id := range s.ReadMethods {
		if !manifest.ValidID.MatchString(id) || methods[id] {
			return fmt.Errorf("invalid sync read method %q", id)
		}
		methods[id] = true
	}
	return nil
}

// PlanSync selects due authorized reads for explicitly enabled accounts. It
// takes no leases, mutates no schedule or cursor, and performs no I/O.
func (pkg Package) PlanSync(now time.Time, accounts []SyncSchedule) ([]SyncRequest, error) {
	sync := pkg.Sync
	if sync == nil || len(accounts) == 0 || now.IsZero() {
		return nil, nil
	}
	if err := sync.validate(); err != nil {
		return nil, err
	}
	if len(sync.ReadMethods) == 0 {
		return nil, nil // The package declares no account read methods.
	}

	methods, err := pkg.syncReadMethods()
	if err != nil {
		return nil, err
	}
	for _, method := range methods {
		if err := method.checkSyncResponsePolicy(false, false); err != nil {
			return nil, err
		}
	}

	var due []SyncRequest
	seen := make(map[string]bool, len(accounts))
	for _, schedule := range accounts {
		if !schedule.Enabled {
			continue
		}
		if !manifest.ValidID.MatchString(schedule.AccountID) || seen[schedule.AccountID] {
			return nil, errors.New("invalid or duplicate sync account")
		}
		seen[schedule.AccountID] = true
		if schedule.NextDueAt.IsZero() || schedule.NextDueAt.After(now) || !schedule.canRead(methods) {
			continue
		}
		due = append(due, SyncRequest{
			ConnectorID:  pkg.Definition.ID,
			FetchKind:    sync.FetchKind,
			AccountID:    schedule.AccountID,
			ScheduledFor: schedule.NextDueAt.UTC(),
			Cadence:      time.Duration(sync.CadenceMinutes) * time.Minute,
			ReadMethods:  slices.Clone(sync.ReadMethods),
		})
	}
	slices.SortFunc(due, func(a, b SyncRequest) int {
		if order := a.ScheduledFor.Compare(b.ScheduledFor); order != 0 {
			return order
		}
		return strings.Compare(a.AccountID, b.AccountID)
	})
	return due, nil
}

func (pkg Package) syncReadMethods() ([]ManifestMethod, error) {
	var methods []ManifestMethod
	for _, id := range pkg.Sync.ReadMethods {
		method, ok := pkg.Methods[id]
		if !ok || method.ID != id || method.Section != "read" || method.Permission != "allow" || method.ApprovalPolicy != "" {
			return nil, fmt.Errorf("sync read method %q: %w", id, connectorcontract.ErrPermissionDenied)
		}
		methods = append(methods, method)
	}
	return methods, nil
}

// ErrSyncResponsePolicy means the driver contract cannot prove that a sync
// page is safe to store under the declared response policy.
var ErrSyncResponsePolicy = errors.New("connector sync response policy is unavailable")

func (method ManifestMethod) checkSyncResponsePolicy(guardConfigured, dataClassesSupported bool) error {
	guardSupported := method.ResponseGuard == "" || method.ResponseGuard == "disabled" ||
		(method.ResponseGuard == verificationCodeGuard && guardConfigured)
	if !guardSupported || (len(method.DataClasses) > 0 && !dataClassesSupported) {
		return fmt.Errorf("sync read method %q: %w", method.ID, ErrSyncResponsePolicy)
	}
	return nil
}

func (schedule SyncSchedule) canRead(methods []ManifestMethod) bool {
	if schedule.Account.ID != schedule.AccountID || schedule.Account.NeedsReauth {
		return false
	}
	for _, method := range methods {
		access := schedule.MethodAccess[method.ID]
		if access.Status != connectorcontract.Granted || access.AccountID != schedule.AccountID {
			return false
		}
		for _, scope := range method.RequiredScopes {
			if access.GrantedScopes == nil || !slices.Contains(*access.GrantedScopes, scope) {
				return false
			}
		}
	}
	return true
}
