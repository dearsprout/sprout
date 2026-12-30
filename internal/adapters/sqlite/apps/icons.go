package apps

import (
	"context"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
)

func (s *AppsStore) AppPages(ctx context.Context, ids []string) (map[string]string, error) {
	return transaction.AppPages(ctx, s.Pool, ids)
}

// AppIconNames resolves a whole page of sessions or references with one read.
// Archived and deleted targets stay absent, including on historical SSE replay.
func (s *AppsStore) AppIconNames(ctx context.Context, ids []string) (map[string]string, error) {
	rows, err := s.Pool.QueryContext(ctx, `SELECT p.session_id,COALESCE(i.data_json->>'name','')
		FROM active_session_settings p JOIN active_sessions a USING(session_id)
		LEFT JOIN active_session_resources i ON i.session_id=p.session_id AND i.kind=?2 AND i.resource_id='current'
		WHERE p.session_id IN (SELECT value FROM json_each(?1)) AND p.kind='app' AND a.archived_at IS NULL`, common.JsonArray(ids), transaction.AppIconKind)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	names := make(map[string]string, len(ids))
	var missing []string
	for rows.Next() {
		var id, name string
		if err := rows.Scan(&id, &name); err != nil {
			return nil, err
		}
		if s.Rules.Apps.ValidIcon(name) {
			names[id] = name
		} else {
			missing = append(missing, id)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(missing) > 0 {
		if err := s.Write(ctx, func(tx *common.Tx) error {
			return transaction.EnsureAppIcons(ctx, tx, missing, names)
		}); err != nil {
			return nil, err
		}
	}
	return names, nil
}
