package common

import (
	"encoding/json"
	"sync"

	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/job/progress"
)

// The lease generation is part of the key. A tardy worker cannot shadow its
// successor, even briefly between reading and publishing a snapshot.
type ProgressKey struct {
	ID         string
	Generation int64
}
type ProgressRow struct {
	workdata.ProgressState
	Raw []byte
}

const ProgressColumns = `w.status,COALESCE(w.phase,''),COALESCE(w.metadata_json->>'delegationRole',''),x.generation,
 CASE WHEN w.status='running' AND w.phase='execute' AND x.lease_expires_at<=utc_now()
 THEN MAX(w.updated_at,x.lease_expires_at) ELSE w.updated_at END,
 COALESCE(x.approval_expires_at>utc_now(),0),COALESCE(x.lease_expires_at>utc_now(),0),
 (SELECT payload_json FROM work_records WHERE work_id=w.work_id AND domain='progress')`

func (p *ProgressRow) ScanAfter(dst ...any) []any {
	return append(dst, &p.State, &p.Phase, &p.Role, &p.Generation, TimeInto(&p.Updated), &p.Approval, &p.Leased, &p.Raw)
}
func (p ProgressRow) Resolve(id string, live *sync.Map) progress.Snapshot {
	var s progress.Snapshot
	if len(p.Raw) > 0 {
		_ = json.Unmarshal(p.Raw, &s)
	}
	if live != nil && p.Leased {
		if v, ok := live.Load(ProgressKey{id, p.Generation}); ok {
			s = v.(*progress.Tracker).Snapshot()
		}
	}
	return p.ProgressState.Resolve(s)
}
