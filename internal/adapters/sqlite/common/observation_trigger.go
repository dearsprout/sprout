package common

import (
	"context"
	"time"

	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"
)

// Use the same per-event forget marks as the memory owner, without advancing
// either of its cursors. All callers alias the source message as m.
const MessageNotForgotten = `NOT EXISTS (SELECT 1 FROM assistant_settings md, json_each(md.settings_json,'$.deleteOnly') f
 WHERE md.setting_id='assistant.maintenance' AND f.key=CAST(m.event_seq AS TEXT))`

// A new assistant message must not displace a user fact from the trigger.
// For goals use the user-authored revisions and progress only. Bookkeeping
// writes evidence-bound entries, may create tracking goals and rewrites
// summaries, including revision/timestamp and the display order of goals.
func ObservationTrigger(ctx context.Context, tx *Tx, sessionID string, through *time.Time, memory string, feedback map[string]string) (*proactivitydata.Trigger, error) {
	var t proactivitydata.Trigger
	var goals, progress string
	err := tx.QueryRowContext(ctx, `SELECT
 COALESCE((SELECT m.event_seq FROM active_session_events se JOIN active_messages m USING(event_seq) JOIN chat_events e USING(event_seq)
 WHERE se.session_id=?1 AND (?2 IS NULL OR m.created_at<=?2) AND m.role='user' AND e.visibility='visible' AND `+MessageNotForgotten+`
 ORDER BY se.event_seq DESC LIMIT 1),0),
 (SELECT json_group_array(json_array(goal_id,revision)) FROM (
 SELECT g.goal_id,max(t.target_revision) revision FROM active_goals g
 LEFT JOIN goal_transitions t ON t.session_id=g.session_id AND t.goal_id=g.goal_id AND t.origin='user_update' AND (?2 IS NULL OR t.recorded_at<=?2)
 WHERE g.session_id=?1 AND (?2 IS NULL OR g.created_at<=?2) AND (g.source='user_goal' OR t.target_revision IS NOT NULL)
 GROUP BY g.goal_id ORDER BY g.goal_id)),
 (SELECT json_group_array(json_array(goal_id,entry_id)) FROM (
 SELECT e.goal_id,e.entry_id FROM active_goal_entries e WHERE e.session_id=?1 AND (?2 IS NULL OR e.created_at<=?2) AND e.kind='progress'
 AND (e.goal_id,e.entry_id) NOT IN (SELECT goal_id,'entry-'||substr(evidence_sha256,1,32)
 FROM goal_evidence_records WHERE session_id=?1)
 ORDER BY e.goal_id,e.entry_id))`, sessionID, TimeBind(through)).Scan(&t.UserSeq, &goals, &progress)
	if err != nil {
		return nil, err
	}
	return tx.Rules.Proactivity.ObservationTrigger(t, goals, progress, memory, feedback), nil
}
