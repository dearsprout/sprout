package transaction

import (
	"context"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
)

// ActivityRoot resolves the same session-bound thread for projection and
// execution progress. Parent links are immutable during a work lease.
const ActivityRoot = `WITH RECURSIVE chain AS (
 SELECT work_id,parent_work_id,session_id,kind,metadata_json,0 AS depth FROM active_work_items WHERE work_id=?1
 UNION ALL SELECT p.work_id,p.parent_work_id,p.session_id,p.kind,p.metadata_json,c.depth+1
 FROM active_work_items p JOIN chain c ON p.work_id=c.parent_work_id AND p.session_id=c.session_id WHERE c.depth<16
 ), root AS (SELECT * FROM chain ORDER BY depth DESC LIMIT 1)`

// QueueActivity coalesces source changes without revoking a lease on unrelated steps.
func QueueActivity(ctx context.Context, tx *common.Tx, id string) error {
	_, err := tx.ExecContext(ctx, ActivityRoot+`
 INSERT INTO activity_monitor_tasks(work_id)
 SELECT work_id FROM root WHERE NOT is_silent_work(kind) AND COALESCE(json_extract(metadata_json,'$.backgroundSilent'),0)=0 AND kind IN `+common.ActivityKinds+`
 AND COALESCE(metadata_json->>'onboardingPhase','')=''
 AND COALESCE(json_extract(metadata_json,'$.delegationContinuation'),0)<>1
 ON CONFLICT(work_id) DO UPDATE SET is_dirty=1`, id)
	return err
}
