package background

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/connector"
	sqlitepkg "github.com/dearsprout/sprout/internal/adapters/sqlite"
	connectorstore "github.com/dearsprout/sprout/internal/adapters/sqlite/connector"
	transaction "github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	connectorcontract "github.com/dearsprout/sprout/internal/capabilities/connector"
	"github.com/dearsprout/sprout/internal/shared/quota"

	"github.com/dearsprout/sprout/internal/shared/telemetry"
)

type ConnectorSync struct {
	plans   []string
	jobs    map[string]connectorcontract.SyncJob
	targets map[string]connector.SyncTarget
}

func ConfigureConnectorSync(ctx context.Context, store *sqlitepkg.Store, catalog *connector.Catalog, targets []connector.SyncTarget, log *slog.Logger) (*ConnectorSync, error) {
	worker := &ConnectorSync{}
	jobs := make([]connectorcontract.SyncJob, 0, len(targets))
	worker.jobs = make(map[string]connectorcontract.SyncJob, len(targets))
	worker.targets = make(map[string]connector.SyncTarget, len(targets))
	for _, target := range targets {
		job, err := catalog.SyncJob(target)
		if errors.Is(err, connector.ErrSyncResponsePolicy) {
			log.Warn("connector sync skipped by response policy", "connector", target.ConnectorID)
			continue
		}
		if err != nil {
			return nil, err
		}
		jobs = append(jobs, job)
		worker.plans = append(worker.plans, job.Plan)
		worker.jobs[job.Plan], worker.targets[job.Plan] = job, target
	}
	store.SetConnectorResearch(worker.plans, func(ctx context.Context, a connectorcontract.SyncAuthorization) (connectorcontract.SyncAuthorization, error) {
		target, ok := worker.targets[a.Plan]
		if !ok || target.ConnectorID != a.ConnectorID || target.AccountID != a.AccountID || target.Generation != a.Generation {
			return connectorcontract.SyncAuthorization{}, connectorcontract.ErrPermissionDenied
		}
		return catalog.AuthorizeSyncRead(ctx, target, a.MethodID)
	})
	if len(jobs) == 0 {
		needed, err := store.NeedsConnectorSyncMaintenance(ctx)
		if err != nil || !needed {
			return nil, err
		}
		return worker, nil
	}
	if err := store.ConfigureConnectorSync(ctx, jobs); err != nil {
		return nil, err
	}
	return worker, nil
}

// Slow authorization checks and driver calls run outside the ordinary tick so
// they cannot postpone local tasks, Feed, or notification delivery.
func (w *ConnectorSync) Run(ctx context.Context, store *sqlitepkg.Store, catalog *connector.Catalog, log *slog.Logger) {
	interval := 5 * time.Second
	if len(w.plans) == 0 {
		interval = time.Minute
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for ctx.Err() == nil {
		claimCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
		claim, err := store.ClaimConnectorSync(claimCtx, w.plans)
		cancel()
		if err == nil && claim.Token != "" {
			round, finish := context.WithTimeout(ctx, 75*time.Second)
			outcome := w.sync(round, store, catalog, claim)
			finish()
			settle, settleCancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
			err = store.FinishConnectorSync(settle, claim, outcome)
			settleCancel()
		}
		if err != nil && ctx.Err() == nil {
			log.Warn("connector sync tick failed", telemetry.FailureAt("connector.sync", err))
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (w *ConnectorSync) sync(ctx context.Context, store *sqlitepkg.Store, catalog *connector.Catalog, claim connectorstore.ConnectorSyncClaim) string {
	job, target := w.jobs[claim.Plan], w.targets[claim.Plan]
	outcome := "complete"
	for _, method := range job.Methods {
		cursor := claim.Cursors[method]
		seen := map[string]bool{cursor: true}
		for index := 0; index < 4; index++ {
			if ctx.Err() != nil {
				return "unavailable"
			}
			owner, err := store.ConnectorResearchOwner(ctx)
			if err != nil {
				return "unavailable"
			}
			page, err := catalog.ReadSyncPage(ctx, target, claim.ScheduledFor, method, cursor)
			switch {
			case errors.Is(err, connectorcontract.ErrInvocationUnknown):
				return "outcome_unknown"
			case errors.Is(err, connectorcontract.ErrPermissionDenied), errors.Is(err, connectorcontract.ErrApprovalRequired), errors.Is(err, connectorcontract.ErrNotFound),
				errors.Is(err, connector.ErrSyncResponsePolicy):
				return "permission_denied"
			case err != nil:
				return "unavailable"
			}
			if page.More && seen[page.Cursor] {
				return "outcome_unknown"
			}
			var owners []transaction.ConnectorResearchOwner
			if owner.SessionID != "" {
				owners = append(owners, owner)
			}
			if err := store.CommitConnectorSyncPage(ctx, claim, method, cursor, page, owners...); err != nil {
				return "outcome_unknown"
			}
			if !page.More {
				break
			}
			cursor = page.Cursor
			seen[cursor] = true
			if index == 3 {
				outcome = "page_limit"
			}
		}
	}
	return outcome
}

func RunConnectorResearchDelivery(ctx context.Context, store *sqlitepkg.Store, log *slog.Logger, models func() []string) {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for ctx.Err() == nil {
		check, cancel := context.WithTimeout(ctx, 90*time.Second)
		var err error
		if len(models()) > 0 && quota.Available(ctx, "proactivity") {
			err = store.DispatchProactiveDelivery(check, time.Now())
		}
		cancel()
		if err != nil && ctx.Err() == nil {
			log.Warn("proactive delivery turn failed", telemetry.FailureAt("delivery.turn", err))
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
