package connector

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	connectorcontract "github.com/dearsprout/sprout/internal/capabilities/connector"
	"github.com/dearsprout/sprout/internal/runtime/job"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	"time"
)

type ConnectorSyncClaim struct {
	Plan         string
	Token        string
	ScheduledFor time.Time
	Cursors      map[string]string
}

func (s *ConnectorStore) NeedsConnectorSyncMaintenance(ctx context.Context) (bool, error) {
	var needed bool
	err := s.Pool.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM connector_sync_accounts WHERE lease_token IS NOT NULL)
		OR EXISTS(SELECT 1 FROM connector_sync_observations)
		OR EXISTS(SELECT 1 FROM connector_research_sources)`).Scan(&needed)
	return needed, err
}

// ConfigureConnectorSync preserves the existing schedule on an exact restart.
// A changed or previously blocked plan needs a new operator generation.
func (s *ConnectorStore) ConfigureConnectorSync(ctx context.Context, jobs []connectorcontract.SyncJob) error {
	return s.Write(ctx, func(tx *common.Tx) error {
		for _, job := range jobs {
			seconds := int64(job.Cadence / time.Second)
			if _, err := tx.ExecContext(ctx, `INSERT INTO connector_sync_accounts
				(connector_id,account_id,fetch_kind,generation,plan_sha256,interval_seconds)
				VALUES (?1,?2,?3,?4,?5,?6) ON CONFLICT (connector_id,account_id) DO UPDATE
				SET fetch_kind=excluded.fetch_kind,generation=excluded.generation,plan_sha256=excluded.plan_sha256,
				interval_seconds=excluded.interval_seconds,cursors_json='{}',next_due_at=utc_now(),scheduled_at=NULL,
				lease_token=NULL,lease_expires_at=NULL,last_outcome='never',settled_at=NULL
				WHERE connector_sync_accounts.generation<excluded.generation
				AND (connector_sync_accounts.lease_expires_at IS NULL OR connector_sync_accounts.lease_expires_at<=utc_now())`,
				job.ConnectorID, job.AccountID, job.FetchKind, job.Generation, job.Plan, seconds); err != nil {
				return err
			}
			var matches bool
			if err := tx.QueryRowContext(ctx, `SELECT generation=?3 AND plan_sha256=?4
				FROM connector_sync_accounts WHERE connector_id=?1 AND account_id=?2`,
				job.ConnectorID, job.AccountID, job.Generation, job.Plan).Scan(&matches); err != nil {
				return err
			}
			if !matches {
				return errors.New("connector sync plan requires a higher idle generation")
			}
		}
		return nil
	})
}

func (s *ConnectorStore) ClaimConnectorSync(ctx context.Context, plans []string) (ConnectorSyncClaim, error) {
	if _, err := s.Pool.ExecContext(ctx, `WITH expired AS (
		SELECT connector_id,account_id FROM connector_sync_accounts
		WHERE lease_expires_at<=utc_now() ORDER BY lease_expires_at LIMIT 16
	) UPDATE connector_sync_accounts AS a SET lease_token=NULL,lease_expires_at=NULL,
		last_outcome='outcome_unknown',settled_at=utc_now()
	FROM expired e WHERE (a.connector_id,a.account_id)=(e.connector_id,e.account_id)`); err != nil {
		return ConnectorSyncClaim{}, err
	}
	if _, err := s.Pool.ExecContext(ctx, `DELETE FROM connector_sync_observations WHERE rowid IN (
		SELECT rowid FROM connector_sync_observations WHERE expires_at<=utc_now()
		ORDER BY expires_at LIMIT 256 )`); err != nil {
		return ConnectorSyncClaim{}, err
	}
	// Maintenance continues after removing all configured targets.
	if _, err := s.Pool.ExecContext(ctx, `DELETE FROM connector_research_sources WHERE rowid IN (
	 SELECT rowid FROM connector_research_sources WHERE expires_at<=utc_now()
	 ORDER BY expires_at LIMIT 256 )`); err != nil {
		return ConnectorSyncClaim{}, err
	}
	if len(plans) == 0 {
		return ConnectorSyncClaim{}, nil
	}
	var claim ConnectorSyncClaim
	err := s.Write(ctx, func(tx *common.Tx) error {
		var connectorID, accountID string
		err := tx.QueryRowContext(ctx, `SELECT connector_id, account_id, plan_sha256, next_due_at, cursors_json
 FROM connector_sync_accounts
 WHERE plan_sha256 IN (SELECT value FROM json_each(?1)) AND lease_token IS NULL
 AND last_outcome<>'outcome_unknown' AND next_due_at<=utc_now()
 ORDER BY next_due_at, connector_id, account_id LIMIT 1`, common.JsonArray(plans)).
			Scan(&connectorID, &accountID, &claim.Plan, common.TimeInto(&claim.ScheduledFor), common.JsonInto(&claim.Cursors))
		if err != nil {
			return err
		}
		claim.Token = recorderr.NewID()
		_, err = tx.ExecContext(ctx, `UPDATE connector_sync_accounts
			SET lease_token=?3,lease_expires_at=(strftime('%Y-%m-%d %H:%M:%f', 'now', '+2 minutes') || '000000+00:00'),scheduled_at=?4,
			next_due_at=(strftime('%Y-%m-%d %H:%M:%f', 'now', (+interval_seconds) || ' seconds') || '000000+00:00')
			WHERE (connector_id,account_id)=(?1,?2)`, connectorID, accountID, claim.Token, common.TimeBind(claim.ScheduledFor))
		return err
	})
	if errors.Is(err, sql.ErrNoRows) {
		return ConnectorSyncClaim{}, nil
	}
	if err != nil {
		return ConnectorSyncClaim{}, err
	}
	return claim, err
}

// CommitConnectorSyncPage advances one method cursor together with its
// observations. A missing, expired or superseded claim cannot write either.
func (s *ConnectorStore) CommitConnectorSyncPage(ctx context.Context, claim ConnectorSyncClaim, method, previous string, page connectorcontract.SyncPage, owners ...transaction.ConnectorResearchOwner) error {
	return s.Write(ctx, func(tx *common.Tx) error {
		var connectorID, accountID string
		var generation int64
		err := tx.QueryRowContext(ctx, `UPDATE connector_sync_accounts
			SET cursors_json=json_set(cursors_json,'$.' || json_quote(?3),?5)
			WHERE plan_sha256=?1 AND lease_token=?2 AND lease_expires_at>utc_now()
			AND coalesce(cursors_json->>(?3),'')=?4 RETURNING connector_id,account_id,generation`,
			claim.Plan, claim.Token, method, previous, page.Cursor).Scan(&connectorID, &accountID, &generation)
		if errors.Is(err, sql.ErrNoRows) {
			return job.ErrLease
		}
		if err != nil {
			return err
		}
		if len(owners) > 1 {
			return recorderr.ErrInvalid
		}
		if len(owners) == 1 {
			if err := transaction.RecordConnectorResearchPage(ctx, tx, owners[0], page, connectorID, accountID, claim.Plan, method, generation); err != nil {
				return err
			}
		}
		if len(page.Observations) == 0 {
			return nil
		}
		wire, err := json.Marshal(page.Observations)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO connector_sync_observations AS existing
			(connector_id,account_id,generation,method_id,observation_id,evidence_json,expires_at)
			SELECT ?1,?2,?3,?4,item.id,item.evidence,(strftime('%Y-%m-%d %H:%M:%f', 'now', '+7 days') || '000000+00:00')
			FROM (SELECT json_extract(value, '$.id') AS "id",json_extract(value, '$.evidence') AS "evidence" FROM json_each(?5)) AS item WHERE true
			ON CONFLICT (connector_id,account_id,generation,method_id,observation_id)
			DO UPDATE SET expires_at=max(existing.expires_at,excluded.expires_at)`,
			connectorID, accountID, generation, method, string(wire))
		return err
	})
}

func (s *ConnectorStore) FinishConnectorSync(ctx context.Context, claim ConnectorSyncClaim, outcome string) error {
	return s.Write(ctx, func(tx *common.Tx) error {
		result, err := tx.ExecContext(ctx, `UPDATE connector_sync_accounts SET lease_token=NULL,lease_expires_at=NULL,
			last_outcome=?3,settled_at=utc_now()
			WHERE plan_sha256=?1 AND lease_token=?2 AND lease_expires_at>utc_now()`, claim.Plan, claim.Token, outcome)
		if err != nil {
			return err
		}
		if common.Affected(result) != 1 {
			return job.ErrLease
		}
		return nil
	})
}
