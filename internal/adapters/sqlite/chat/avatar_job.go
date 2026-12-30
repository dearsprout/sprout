package chat

import (
	"context"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	data "github.com/dearsprout/sprout/internal/features/identity/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/shared/record"
)

// Selection and invalidation of the previous worker are one write. The
// attachment may have been deleted while its content was being prepared.
func (s *ChatStore) SelectAvatar(ctx context.Context, w workdata.Work, id string, change data.AvatarUpdate, job *data.AvatarJob) (data.AvatarState, error) {
	return s.changeAvatar(ctx, change, func(tx *common.Tx, current data.AvatarState) error {
		if _, err := transaction.AssertLease(ctx, tx, w); err != nil {
			return err
		}
		if id == "" {
			if err := transaction.StoreDomain(ctx, tx, w.ID, "avatar_share", struct{}{}); err != nil {
				return err
			}
			_, err := tx.ExecContext(ctx, "DELETE FROM avatar_job")
			return err
		}
		var exists bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM active_avatar_candidates JOIN active_artifacts USING(session_id,artifact_id)
  WHERE candidate_id=? AND deleted_at IS NULL AND content_sha256 IS NOT NULL)`, id).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			return record.ErrNotFound
		}
		if job != nil && job.Motion.Origin != "" && job.Motion.Outcome == "" {
			if err := transaction.StoreDomain(ctx, tx, w.ID, "avatar_share", struct{}{}); err != nil {
				return err
			}
		} else if current.Job == nil || current.Job.CandidateID != id {
			if err := transaction.StoreDomain(ctx, tx, w.ID, "avatar_share", id); err != nil {
				return err
			}
		}
		if job == nil {
			if current.Job == nil || current.Job.CandidateID != id {
				return record.ErrConflict
			}
			return nil
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO avatar_job(singleton,avatar_job_id,candidate_id,status,next_attempt_at,slots_json) VALUES(1,?,?,?,NULL,?)
  ON CONFLICT(singleton) DO UPDATE SET avatar_job_id=excluded.avatar_job_id,candidate_id=excluded.candidate_id,status=excluded.status,next_attempt_at=NULL,slots_json=excluded.slots_json`,
			job.ID, id, job.Status, common.JsonBind(job.Slots))
		if err != nil {
			return err
		}
		return saveMotion(ctx, tx, *job)
	})
}

// The random job ID also fences an old A after an A -> B -> A switch.
func (s *ChatStore) AdvanceAvatarJob(ctx context.Context, job data.AvatarJob, change data.AvatarUpdate) (data.AvatarState, error) {
	return s.changeAvatar(ctx, change, func(tx *common.Tx, _ data.AvatarState) error {
		var retry *time.Time
		if job.RetryAt != 0 {
			at := time.Unix(job.RetryAt, 0)
			retry = &at
		}
		result, err := tx.ExecContext(ctx, `UPDATE avatar_job SET status=?,next_attempt_at=?,slots_json=? WHERE avatar_job_id=? AND candidate_id=?`,
			job.Status, common.TimeBind(retry), common.JsonBind(job.Slots), job.ID, job.CandidateID)
		if err != nil {
			return err
		}
		if common.Affected(result) != 1 {
			return record.ErrConflict
		}
		if err := saveMotion(ctx, tx, job); err != nil {
			return err
		}
		if job.Motion.Outcome != "" {
			return transaction.QueueAvatarPublication(ctx, tx, job.Motion.Origin)
		}
		return nil
	})
}

func saveMotion(ctx context.Context, tx *common.Tx, job data.AvatarJob) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO avatar_motion_plans(candidate_id,avatar_job_id,assets_json,plan_json) VALUES(?,?,?,?)
 ON CONFLICT(candidate_id) DO UPDATE SET avatar_job_id=excluded.avatar_job_id,assets_json=excluded.assets_json,plan_json=excluded.plan_json`,
		job.CandidateID, job.ID, common.JsonBind(job.Assets), common.JsonBind(job.Motion))
	return err
}

// Remove the durable marker only after filesystem cleanup. A crash can
// repeat the idempotent removal, never lose the list of directories.
func (s *ChatStore) AvatarCleanup(ctx context.Context) ([]string, error) {
	rows, err := s.Pool.QueryContext(ctx, "SELECT candidate_id FROM avatar_cleanup_tasks LIMIT 32")
	if err != nil {
		return nil, err
	}
	return common.CollectRows(rows, common.ScanScalar[string])
}
func (s *ChatStore) FinishAvatarCleanup(ctx context.Context, id string) error {
	return s.Write(ctx, func(tx *common.Tx) error {
		_, err := tx.ExecContext(ctx, "DELETE FROM avatar_cleanup_tasks WHERE candidate_id=?", id)
		return err
	})
}
