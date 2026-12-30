package transaction

import (
	"context"
	"database/sql"
)

// Follow the actual delegation recipient, never a model's brief or a previous
// window owner. Only the browser may inherit the originating call, even when
// an intermediate private coordinator was involved.
func ActiveVoiceCall(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, active func(string, string) bool, session, work string) (string, error) {
	if active == nil {
		return "", nil
	}
	var call string
	err := q.QueryRowContext(ctx, ApprovalLineage+`SELECT coalesce((SELECT c.call_id FROM lineage l JOIN voice_tasks t ON t.work_id=l.id
		JOIN active_voice_transcripts c USING(call_id) WHERE c.session_id=?2 AND NOT c.has_ended),'')`, work, session).Scan(&call)
	if err != nil || call == "" || !active(session, call) {
		return "", err
	}
	return call, nil
}

const ApprovalLineage = `WITH RECURSIVE lineage(id,depth) AS (
		SELECT work_id,0 FROM active_work_items WHERE work_id=?1 AND session_id=?2
			AND NOT coalesce(metadata_json->>'scheduled',0) AND NOT coalesce(metadata_json->>'backgroundSilent',0)
			AND (kind='chat' OR (kind='subagent' AND metadata_json->>'delegationRole'='browser'))
		UNION ALL
		SELECT w.metadata_json->>'delegationRecipientId',l.depth+1 FROM lineage l
			JOIN active_work_items w ON w.work_id=l.id AND w.session_id=?2
			WHERE w.kind='subagent' AND l.depth<2
			AND NOT coalesce(w.metadata_json->>'scheduled',0) AND NOT coalesce(w.metadata_json->>'backgroundSilent',0)
	)
	`
