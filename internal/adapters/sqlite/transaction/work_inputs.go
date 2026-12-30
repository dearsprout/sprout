package transaction

import (
	"context"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"

	appsdata "github.com/dearsprout/sprout/internal/features/apps/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
)

func CheckWorkInputSequence(ctx context.Context, tx *common.Tx, work workdata.Work, sequence int64) error {
	if work.Scheduled || !work.KindPolicy().Conversational {
		return nil
	}
	var pending bool
	err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM work_inputs WHERE work_id=?1 AND input_seq>?2)", work.ID, sequence).Scan(&pending)
	if err == nil && pending {
		return workdata.ErrWorkInputPending
	}
	return err
}

func CheckNewActionWorkInput(ctx context.Context, tx *common.Tx, work workdata.Work, checkpoint runagent.Checkpoint) error {
	if work.Scheduled || !work.KindPolicy().Conversational {
		return nil
	}
	// A builder's terminal tool is validated directly, without a dispatch
	// intent. Fence the result against additions that arrived during review.
	if work.DelegationRole == workdata.DelegationAppBuilder && checkpoint.Completed {
		return CheckWorkInputSequence(ctx, tx, work, checkpoint.Offsets["1"])
	}
	if !checkpoint.CheckInput {
		if checkpoint.InFlight == nil {
			return nil
		}
		var previous string
		if err := tx.QueryRowContext(ctx, "SELECT COALESCE((SELECT cursor_json->>'$.InFlight.ID' FROM run_cursors WHERE run_id=?1),'')", work.ID).Scan(&previous); err != nil {
			return err
		}
		if checkpoint.InFlight.ID == previous {
			return nil
		}
	}
	if err := CheckProcessResultSequence(ctx, tx, work, checkpoint.Offsets["2"]); err != nil {
		return err
	}
	return CheckWorkInputSequence(ctx, tx, work, checkpoint.Offsets["1"])
}

func PendingBuildInputs(ctx context.Context, db common.Queryer, id string, b appsdata.Build) (appsdata.Build, error) {
	rows, err := db.QueryContext(ctx, `SELECT input_seq,text FROM work_inputs WHERE work_id=?1 AND input_seq>?2 ORDER BY input_seq`, id, b.InputSeq)
	if err != nil {
		return b, err
	}
	defer rows.Close()
	for rows.Next() {
		var seq int64
		var message string
		if err := rows.Scan(&seq, &message); err != nil {
			return b, err
		}
		b.ApplyInput(seq, message)
	}
	return b, rows.Err()
}
