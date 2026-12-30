package transaction

import (
	"context"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	data "github.com/dearsprout/sprout/internal/features/proactivity/contract"
)

// Use the directory's live publication join. State is already persisted by the
// app. Reading it here needs neither a script evaluation nor another lease.
func observationApps(ctx context.Context, tx *common.Tx) ([]data.App, error) {
	rows, err := tx.QueryContext(ctx, `WITH builds AS (
 SELECT coalesce(b.payload_json->>'published',b.payload_json->>'$.brief.app_id',b.payload_json->>'id') AS app_id,
 w.session_id, w.status, w.created_at, w.terminalized_at,
 CASE WHEN json_valid(w.terminal_detail) AND b.payload_json->>'published' IS NOT NULL THEN w.terminal_detail->>'summary' END AS description,
 row_number() OVER (PARTITION BY coalesce(b.payload_json->>'published',b.payload_json->>'$.brief.app_id',b.payload_json->>'id') ORDER BY w.created_at DESC,w.rowid DESC) AS pos
 FROM work_records b JOIN active_work_items w USING(work_id)
 WHERE b.domain='app_builder'
 )
 SELECT p.session_id,p.title,a.created_at,
 max(a.updated_at,coalesce(pub.published_at,''),coalesce(b.terminalized_at,b.created_at,''),
 coalesce((SELECT e.created_at FROM active_session_events se JOIN chat_events e USING(event_seq)
 WHERE se.session_id=p.session_id AND e.event_name='app.updated' ORDER BY se.event_seq DESC LIMIT 1),'')) AS activity,
 (SELECT m.created_at FROM active_session_events se JOIN active_messages m USING(event_seq) JOIN chat_events e USING(event_seq)
 WHERE se.session_id=p.session_id AND e.visibility='visible' AND m.role='user' AND `+common.MessageNotForgotten+`
 ORDER BY se.event_seq DESC LIMIT 1),
 coalesce(d.origin_session_id,(SELECT session_id FROM builds WHERE app_id=p.session_id ORDER BY created_at LIMIT 1),''),
 coalesce((SELECT description FROM builds WHERE app_id=p.session_id AND description IS NOT NULL ORDER BY pos LIMIT 1),''),
 CASE WHEN b.status IN ('queued','running') THEN 'building' WHEN b.status IN ('failed','cancelled') THEN 'failed' ELSE 'ready' END,
 CASE WHEN pub.publication_id IS NOT NULL THEN d.state_json END, pub.definition_json, pub.published_at
 `+currentAppSources+`
 LEFT JOIN builds b ON b.app_id=p.session_id AND b.pos=1
 WHERE p.kind='app' AND a.archived_at IS NULL
 ORDER BY activity DESC,p.session_id LIMIT ?1`, data.AppLimit, StaticAppCurrent, StaticAppVersion)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var p data.Packet
	remaining := data.AppBudget
	for rows.Next() {
		var s data.App
		var state, definition []byte
		var at any
		if err := rows.Scan(&s.ID, &s.Title, common.TimeInto(&s.CreatedAt), common.TimeInto(&s.UpdatedAt), common.NullableTimeInto(&s.LastUsedAt), &s.SessionID, &s.Description, &s.State, &state, &definition, &at); err != nil {
			return nil, err
		}
		if readableDynamicPublication(definition, at) {
			s.Content = tx.Rules.Proactivity.AppContent(state)
		}
		tx.Rules.Proactivity.AddApp(&p, s, &remaining)
	}
	return p.Apps, rows.Err()
}
