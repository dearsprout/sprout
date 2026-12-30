package connector

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	cc "github.com/dearsprout/sprout/internal/capabilities/connector"
)

func (s *ConnectorStore) DeviceCapabilities(ctx context.Context, id, cap string) ([]cc.DeviceCapability, error) {
	rows, err := s.Pool.QueryContext(ctx, `SELECT installation_id,capability_id,authorization,is_enabled,updated_at,synced_at
 FROM ios_capabilities WHERE (?1='' OR installation_id=?1) AND (?2='' OR capability_id=?2)
 ORDER BY synced_at DESC,updated_at DESC,installation_id,capability_id`, id, cap)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []cc.DeviceCapability
	for rows.Next() {
		var v cc.DeviceCapability
		if err := rows.Scan(&v.Installation, &v.Capability, &v.Authorization, &v.Enabled, common.TimeInto(&v.UpdatedAt), common.NullableTimeInto(&v.SyncedAt)); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func (s *ConnectorStore) PutDeviceCapability(ctx context.Context, v cc.DeviceCapability) (cc.DeviceCapability, error) {
	err := s.Pool.QueryRowContext(ctx, `INSERT INTO ios_capabilities(installation_id,capability_id,authorization,is_enabled)
 VALUES(?1,?2,?3,?4) ON CONFLICT(installation_id,capability_id) DO UPDATE SET
 updated_at=CASE WHEN is_enabled<>?4 OR authorization<>?3 THEN utc_now() ELSE updated_at END,
 is_enabled=?4,authorization=?3,
 generated_at=CASE WHEN ?5 THEN generated_at END,synced_at=CASE WHEN ?5 THEN synced_at END,snapshot_json=CASE WHEN ?5 THEN snapshot_json END
 RETURNING updated_at`, v.Installation, v.Capability, v.Authorization, v.Enabled, v.Available()).Scan(common.TimeInto(&v.UpdatedAt))
	return v, err
}
func (s *ConnectorStore) DisconnectDevices(ctx context.Context, cap string) error {
	_, err := s.Pool.ExecContext(ctx, `UPDATE ios_capabilities SET is_enabled=0,snapshot_json=NULL,generated_at=NULL,synced_at=NULL,updated_at=utc_now() WHERE capability_id=?`, cap)
	return err
}

func (s *ConnectorStore) PutDeviceSnapshot(ctx context.Context, id, cap string, generated time.Time, raw json.RawMessage) (time.Time, error) {
	var synced time.Time
	err := s.Write(ctx, func(tx *common.Tx) error {
		err := tx.QueryRowContext(ctx, `UPDATE ios_capabilities SET generated_at=?3,synced_at=utc_now(),snapshot_json=?4
    WHERE installation_id=?1 AND capability_id=?2 AND is_enabled AND authorization='authorized' AND (generated_at IS NULL OR generated_at<=?3)
    RETURNING synced_at`, id, cap, common.TimeBind(generated.UTC()), string(raw)).Scan(common.TimeInto(&synced))
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		err = tx.QueryRowContext(ctx, `SELECT synced_at FROM ios_capabilities WHERE installation_id=? AND capability_id=? AND is_enabled AND synced_at IS NOT NULL`, id, cap).Scan(common.TimeInto(&synced))
		if errors.Is(err, sql.ErrNoRows) {
			return cc.ErrDeviceConflict
		}
		return err
	})
	return synced, err
}

func (s *ConnectorStore) DeviceSnapshot(ctx context.Context, id, cap string) (json.RawMessage, time.Time, error) {
	var raw string
	var synced time.Time
	err := s.Pool.QueryRowContext(ctx, `SELECT snapshot_json,synced_at FROM ios_capabilities WHERE installation_id=? AND capability_id=? AND is_enabled AND authorization='authorized' AND snapshot_json IS NOT NULL`, id, cap).Scan(&raw, common.TimeInto(&synced))
	if errors.Is(err, sql.ErrNoRows) {
		err = cc.ErrOffline
	}
	return json.RawMessage(raw), synced, err
}

func (s *ConnectorStore) LocalPermissions(ctx context.Context, id string) (string, map[string]string, error) {
	var rev, raw string
	modes := map[string]string{}
	err := s.Pool.QueryRowContext(ctx, "SELECT revision_sha256,overrides_json FROM connector_permissions WHERE connector_id=?", id).Scan(&rev, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return "", modes, nil
	}
	if err == nil {
		err = json.Unmarshal([]byte(raw), &modes)
	}
	return rev, modes, err
}
func (s *ConnectorStore) SaveLocalPermissions(ctx context.Context, id, old, rev string, modes map[string]string) error {
	raw, err := json.Marshal(modes)
	if err != nil {
		return err
	}
	res, err := s.Pool.ExecContext(ctx, `INSERT INTO connector_permissions(connector_id,revision_sha256,overrides_json) VALUES(?1,?2,?3)
 ON CONFLICT(connector_id) DO UPDATE SET revision_sha256=?2,overrides_json=?3 WHERE revision_sha256=?4`, id, rev, string(raw), old)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return cc.ErrPermissionConflict
	}
	return nil
}
