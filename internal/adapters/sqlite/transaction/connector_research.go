package transaction

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	connectorcontract "github.com/dearsprout/sprout/internal/capabilities/connector"
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

type ConnectorResearchOwner struct {
	SessionID string
	Epoch     int64
}

const ConnectorResearchOwnerSQL = `SELECT p.session_id,p.research_generation FROM active_session_settings p
 JOIN active_sessions s USING(session_id) WHERE p.is_primary AND s.archived_at IS NULL AND p.settings_json->'followups'='true'`

func requireConnectorResearchOwner(ctx context.Context, tx *common.Tx, o ConnectorResearchOwner) error {
	if o.SessionID == "" || o.Epoch < 1 {
		return recorderr.ErrConflict
	}
	var current ConnectorResearchOwner
	err := tx.QueryRowContext(ctx, ConnectorResearchOwnerSQL+` AND p.session_id=?1 `, o.SessionID).Scan(&current.SessionID, &current.Epoch)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && current != o) {
		return recorderr.ErrConflict
	}
	return err
}

func RecordConnectorResearchPage(ctx context.Context, tx *common.Tx, owner ConnectorResearchOwner, page connectorcontract.SyncPage, connectorID, accountID, plan, method string, generation int64) error {
	if err := requireConnectorResearchOwner(ctx, tx, owner); err != nil {
		return err
	}
	a := page.Authorization
	if a == nil || !a.Valid() || a.ConnectorID != connectorID || a.AccountID != accountID || a.Plan != plan || a.MethodID != method || a.Generation != generation {
		return recorderr.ErrConflict
	}
	var now time.Time
	if err := tx.QueryRowContext(ctx, `SELECT utc_now()`).Scan(common.TimeInto(&now)); err != nil {
		return err
	}
	for _, observation := range page.Observations {
		source, err := proactivitydata.NewConnectorSource(owner.SessionID, owner.Epoch, *a, observation.ID, observation.Evidence, now, now.Add(proactivitydata.ConnectorLifetime))
		if err != nil {
			return err
		}
		raw, err := json.Marshal(source)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO connector_research_sources AS existing
   (source_id,session_id,research_generation,connector_id,account_id,generation,plan_sha256,method_id,observation_id,source_json,observed_at,verified_at,expires_at,protected_evidence_json)
   VALUES(?1,?2,?3,?4,?5,?6,?7,?8,?9,?10,?11,?11,?12,?13)
   ON CONFLICT(source_id) DO UPDATE SET verified_at=excluded.verified_at,expires_at=max(existing.expires_at,excluded.expires_at)`, source.ID, owner.SessionID, owner.Epoch, connectorID, accountID, generation, plan, method, observation.ID, string(raw), common.TimeBind(now), common.TimeBind(source.ExpiresAt), common.JsonBind(observation.Evidence))
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO connector_research_pointers
   (session_id,research_generation,connector_id,account_id,generation,plan_sha256,method_id,observation_id,source_id)
   VALUES(?1,?2,?3,?4,?5,?6,?7,?8,?9)
   ON CONFLICT(session_id,research_generation,connector_id,account_id,generation,plan_sha256,method_id,observation_id)
   DO UPDATE SET source_id=excluded.source_id`, owner.SessionID, owner.Epoch, connectorID, accountID, generation, plan, method, observation.ID, source.ID)
		if err != nil {
			return err
		}
	}
	return nil
}

// The caller must first verify live authorization outside its transaction.
// These checks enforce only the local owner, configured plans and exact version.
const connectorResearchReadSQL = `SELECT r.source_json,r.observed_at,r.expires_at FROM connector_research_sources r
 JOIN connector_research_pointers l ON l.source_id=r.source_id
 JOIN connector_sync_accounts a ON a.connector_id=r.connector_id AND a.account_id=r.account_id AND a.generation=r.generation AND a.plan_sha256=r.plan_sha256
 JOIN active_session_settings p ON p.session_id=r.session_id AND p.research_generation=r.research_generation
 JOIN active_sessions s ON s.session_id=p.session_id
 WHERE r.session_id=?1 AND r.plan_sha256 IN (SELECT value FROM json_each(?2)) AND r.expires_at>?3 AND r.observed_at<=?3
 AND p.is_primary AND p.settings_json->'followups'='true' AND s.archived_at IS NULL`

func ReadConnectorResearchSources(ctx context.Context, tx *common.Tx, sessionID string, plans []string, now time.Time) ([]proactivitydata.ConnectorSource, error) {
	if len(plans) == 0 {
		return nil, nil
	}
	rows, err := tx.QueryContext(ctx, connectorResearchReadSQL+` ORDER BY r.observed_at DESC,r.source_id LIMIT 4 `, sessionID, common.JsonArray(plans), common.TimeBind(now))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []proactivitydata.ConnectorSource
	for rows.Next() {
		var raw []byte
		var observed, expires time.Time
		if err := rows.Scan(&raw, common.TimeInto(&observed), common.TimeInto(&expires)); err != nil {
			return nil, err
		}
		var source proactivitydata.ConnectorSource
		if err := json.Unmarshal(raw, &source); err != nil {
			return nil, err
		}
		source.ObservedAt, source.ExpiresAt = observed, expires
		if source.Valid(now) {
			result = append(result, source)
		}
	}
	return result, rows.Err()
}

func ConnectorResearchSourcesCurrent(ctx context.Context, tx *common.Tx, sessionID string, plans []string, sources []proactivitydata.ConnectorSource, now time.Time) (bool, error) {
	if len(sources) > 4 {
		return false, nil
	}
	seen := map[string]bool{}
	for _, source := range sources {
		if source.SessionID != sessionID || !source.Valid(now) || seen[source.ID] {
			return false, nil
		}
		seen[source.ID] = true
		var raw []byte
		var observed, expires time.Time
		err := tx.QueryRowContext(ctx, connectorResearchReadSQL+` AND r.source_id=?4 `, sessionID, common.JsonBind(plans), common.TimeBind(now), source.ID).Scan(&raw, common.TimeInto(&observed), common.TimeInto(&expires))
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		var current proactivitydata.ConnectorSource
		if err := json.Unmarshal(raw, &current); err != nil {
			return false, err
		}
		current.ObservedAt, current.ExpiresAt = observed, expires
		if !current.Valid(now) || current.ID != source.ID || !current.ObservedAt.Equal(source.ObservedAt) {
			return false, nil
		}
	}
	return true, nil
}
