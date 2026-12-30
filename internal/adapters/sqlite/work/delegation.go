package work

import (
	"context"
	"errors"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	artifactsdata "github.com/dearsprout/sprout/internal/features/artifacts/contract"
	delegationdata "github.com/dearsprout/sprout/internal/features/delegation/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

// SubmitDelegatedWork records the immediate recipient independently of a
// child follow-up's prior child, which still supplies that worker's context.
func (s *WorkStore) SubmitDelegatedWork(ctx context.Context, parent workdata.Work, input workdata.Submission, prepare delegationdata.Prepare) (workdata.Work, error) {
	if prepare == nil {
		return workdata.Work{}, recorderr.ErrInvalid
	}
	var child workdata.Work
	err := s.Write(ctx, func(tx *common.Tx) error {
		saved, agent, err := transaction.LeasedDelegationWork(ctx, tx, parent)
		if err != nil {
			return err
		}
		// Lease identity is a storage invariant, independent of product roles.
		if agent != saved.AgentID() {
			return recorderr.ErrInvalid
		}
		var previous *workdata.Work
		if input.ParentID != saved.ID {
			value, err := transaction.ResumeWork(ctx, tx, tx.QueryRowContext(ctx, transaction.WorkSelect+" WHERE w.session_id=?1 AND w.work_id=?2", saved.SessionID, input.ParentID))
			if err != nil {
				return transaction.Missing(err)
			}
			previous = &value
		}
		prepared, err := prepare(saved, previous)
		if err != nil {
			return err
		}
		if prepared.ID != input.ID || prepared.SessionID != saved.SessionID || prepared.ParentID != input.ParentID || prepared.DelegationRecipientID != saved.ID {
			return recorderr.ErrInvalid
		}
		input = prepared

		if input.BrowserWindowID == "" {
			return transaction.Submit(ctx, tx, input, &child)
		}
		var replay, openedByParent bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM active_work_items WHERE work_id=?1),
			EXISTS(SELECT 1 FROM active_browser_runs WHERE session_id=?2 AND browser_run_id=?3 AND work_id=?4)`,
			input.ID, input.SessionID, input.BrowserWindowID, saved.ID).Scan(&replay, &openedByParent); err != nil {
			return err
		}
		if err := transaction.Submit(ctx, tx, input, &child); err != nil || replay {
			return err
		}
		run, err := transaction.ScanBrowser(tx.QueryRowContext(ctx, `UPDATE browser_runs SET work_id=?3, status='ready', reason='', revision=revision+1, updated_at=utc_now()
			WHERE session_id=?1 AND browser_run_id=?2 AND runtime_kind='cloud'
				AND status IN ('ready','waiting_for_user') AND controller='assistant' AND expires_at>utc_now()
				AND (work_id IS NULL OR work_id=?4 OR EXISTS(SELECT 1 FROM active_work_items w
					WHERE w.work_id=browser_runs.work_id AND w.session_id=browser_runs.session_id
						AND w.status IN ('completed','failed')))
			RETURNING `+transaction.BrowserFields, input.SessionID, input.BrowserWindowID, input.ID, saved.ID))
		if errors.Is(err, recorderr.ErrNotFound) {
			return recorderr.ErrConflict
		}
		if err != nil {
			return err
		}
		if openedByParent {
			return transaction.AppendBrowserUpdate(ctx, tx, run)
		}
		return transaction.AnnounceBrowserWindow(ctx, tx, run)
	})
	return child, err
}

// ParkDelegation retains the coordinator's work ID and releases the worker slot.
// If all children settled before the park, the original work is immediately claimable.
func (s *WorkStore) ParkDelegation(ctx context.Context, work workdata.Work, checkpoint runagent.Checkpoint, policy delegationdata.WaitPolicy) (bool, error) {
	if policy == nil {
		return false, recorderr.ErrInvalid
	}
	var hasChildren bool
	err := s.Write(ctx, func(tx *common.Tx) error {
		saved, agent, err := transaction.LeasedDelegationWork(ctx, tx, work)
		if err != nil {
			return err
		}
		seq, err := policy(saved, checkpoint)
		if err != nil {
			return err
		}
		if agent != "work:"+saved.ID {
			return recorderr.ErrInvalid
		}
		if err := transaction.CheckWorkInputSequence(ctx, tx, work, seq); err != nil {
			return err
		}

		var unsettled bool
		if err := tx.QueryRowContext(ctx, `SELECT
			EXISTS (SELECT 1 FROM active_work_items w WHERE `+transaction.DelegatedChildren+`),
			EXISTS (SELECT 1 FROM active_work_items w WHERE `+transaction.UnsettledDelegatedChildren+`)`,
			work.SessionID, work.ID).Scan(&hasChildren, &unsettled); err != nil || !hasChildren {
			return err
		}
		if err := transaction.StoreDomain(ctx, tx, work.ID, "join", map[string]int64{"draft": checkpoint.FinalSeq}); err != nil {
			return err
		}
		phase, status := "admission", "queued"
		if unsettled {
			phase, status = transaction.DelegationWaitPhase, "running"
		}
		if _, err = tx.ExecContext(ctx, `UPDATE work_items SET status=?2,phase=?3,lease_owner_id=NULL,updated_at=utc_now()
			WHERE work_id=?1`, work.ID, status, phase); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `UPDATE work_executions SET lease_expires_at=NULL WHERE work_id=?1`, work.ID); err != nil {
			return err
		}
		return transaction.QueueActivity(ctx, tx, work.ID)
	})
	return hasChildren && err == nil, err
}

func (s *WorkStore) DelegatedChildren(ctx context.Context, work workdata.Work) ([]workdata.Work, error) {
	return s.listWork(ctx, transaction.WorkSelect+` WHERE `+transaction.DelegatedChildren+`
 AND NOT EXISTS(SELECT 1 FROM active_work_items n WHERE n.session_id=w.session_id AND n.metadata_json->>'previousRunId'=w.work_id AND n.metadata_json->>'delegationRecipientId'=?2)
 ORDER BY w.created_at,w.work_id`, work.SessionID, work.ID)
}

func (s *WorkStore) DelegatedResults(ctx context.Context, continuation workdata.Work) ([]workdata.Work, error) {
	if !continuation.DelegationContinuation || continuation.Kind != workdata.KindChat || continuation.ParentID == "" {
		return nil, recorderr.ErrInvalid
	}
	rows, err := s.Pool.QueryContext(ctx, transaction.WorkSelect+` WHERE `+transaction.DelegatedResultFilter+` ORDER BY w.created_at,w.work_id`,
		continuation.SessionID, continuation.ParentID, continuation.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var results []workdata.Work
	for rows.Next() {
		child, err := ReadWork(rows)
		if err != nil {
			return nil, err
		}
		results = append(results, child)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(results) == 0 {
		return nil, recorderr.ErrNotFound
	}
	files, err := transaction.DelegatedArtifacts(ctx, s.Pool, continuation)
	if err != nil {
		return nil, err
	}
	for i := range results {
		for _, item := range files {
			if item.WorkID == results[i].ID {
				results[i].Deliverables = append(results[i].Deliverables, artifactsdata.Result(item.Artifact))
			}
		}
	}
	return results, nil
}
