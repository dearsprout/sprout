package work_test

import (
	"fmt"
	"testing"

	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	work "github.com/dearsprout/sprout/internal/features/work/contract"
)

func TestModelImagesAcrossRetainedRecords(t *testing.T) {
	s, ctx := sqltest.Database(t)
	sid := sqltest.TaskMovePrimary(t, s).ID
	w, err := s.Submit(ctx, work.Submission{SessionID: sid, Text: "pending"})
	sqltest.Require(t, err)
	seen := map[string]bool{}
	ref := func(i int) string {
		sum := fmt.Sprintf("%064x", i)
		seen[sum] = false
		return fmt.Sprintf(`{"Images":[{"sha256":"%s"}]}`, sum)
	}
	exec := func(q string, args ...any) {
		t.Helper()
		_, err := s.Pool.ExecContext(ctx, q, args...)
		sqltest.Require(t, err)
	}
	exec("INSERT INTO run_cursors VALUES('child',?,1,?)", w.ID, ref(1))
	exec("INSERT INTO run_items VALUES('child',1,?)", ref(2))
	exec("INSERT INTO run_call_receipts VALUES('child',1,'call',lower(hex(zeroblob(32))),1,0,?)", ref(3))
	exec("INSERT INTO run_inputs VALUES(?,1,?)", w.ID, ref(4))
	exec("INSERT INTO work_records VALUES(?,'app_builder',?)", w.ID, fmt.Sprintf(`{"images": [ %s ]}`, ref(5)))
	exec("INSERT INTO feed_records VALUES(?,'stage',?)", w.ID, ref(6))
	exec("UPDATE work_executions SET checkpoint_json=? WHERE work_id=?", ref(7), w.ID)
	exec("INSERT INTO restart_checkpoints(agent_id,kind,created_at,updated_at,work_id,payload_json) VALUES('worker','local',1,1,?,?)", w.ID, ref(8))
	exec("UPDATE work_items SET metadata_json=json_set(metadata_json,'$.inheritedContext',?) WHERE work_id=?", ref(9), w.ID)
	sqltest.Require(t, s.VisitModelImages(ctx, func(session, digest string) {
		if session != sid {
			t.Fatal("incorrect session")
		}
		seen[digest] = true
	}))
	for key, ok := range seen {
		if !ok {
			t.Errorf("missing reference %s", key)
		}
	}
}
