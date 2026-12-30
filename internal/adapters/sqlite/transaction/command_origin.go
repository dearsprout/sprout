package transaction

import (
	"context"
	"database/sql"
	"errors"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	work "github.com/dearsprout/sprout/internal/features/work/contract"
)

// LoadCommandOrigin reconstructs provenance from the actual job run, watcher
// wake or delegation chain. Neither tool arguments nor a resume can supply it.
func LoadCommandOrigin(ctx context.Context, tx *common.Tx, w *work.Work) error {
	w.CommandSource, w.CommandCreator = "", ""
	switch w.Kind {
	case work.KindResearch:
		if !w.Scheduled {
			return nil
		}
		var evidence []byte
		err := tx.QueryRowContext(ctx, `SELECT 'watcher',o.payload_json->>'creator',e.payload_json FROM work_records o
 JOIN work_records e USING(work_id) WHERE o.work_id=?1 AND o.domain='watcher_origin' AND e.domain='watcher_evidence'
 UNION ALL
 SELECT 'cron',coalesce(i.created_by_work_id,''),NULL FROM job_runs r JOIN active_job_inputs i USING(job_id)
 WHERE r.request_id=?1 AND r.status='running' AND i.session_id=?2 AND i.kind='followup'
 AND i.archived_at IS NULL AND i.status<>'cancelled' AND `+UserDeviceTaskOrigin+`
 AND NOT EXISTS(SELECT 1 FROM app_followups WHERE job_id=r.job_id) LIMIT 1`, w.ID, w.SessionID).Scan(&w.CommandSource, &w.CommandCreator, &evidence)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err == nil && w.CommandSource == "watcher" {
			w.WatcherEvidence = evidence
		}
		return err
	case work.KindSubagent:
		err := tx.QueryRowContext(ctx, `WITH RECURSIVE chain(id,depth) AS (
 SELECT ?1,0 UNION ALL SELECT w.metadata_json->>'delegationRecipientId',c.depth+1
 FROM chain c JOIN active_work_items w ON w.work_id=c.id AND w.session_id=?2
 WHERE c.depth<2 AND w.kind='subagent' AND coalesce(w.metadata_json->>'delegationRole','')=''
 AND NOT coalesce(w.metadata_json->>'backgroundSilent',0) AND NOT coalesce(w.metadata_json->>'scheduled',0))
 SELECT 'delegation',w.work_id FROM chain c JOIN active_work_items w ON w.work_id=c.id AND w.session_id=?2
 WHERE w.kind='chat' AND NOT coalesce(w.metadata_json->>'scheduled',0)
 AND NOT coalesce(w.metadata_json->>'backgroundSilent',0) AND coalesce(w.metadata_json->>'onboardingPhase','')=''`, w.ID, w.SessionID).Scan(&w.CommandSource, &w.CommandCreator)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		return err
	}
	return nil
}
