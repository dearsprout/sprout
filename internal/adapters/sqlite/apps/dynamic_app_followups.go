package apps

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	dynamicdata "github.com/dearsprout/sprout/internal/features/apps/dynamic/contract"
	schedulesdata "github.com/dearsprout/sprout/internal/features/schedules/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	"slices"
	"strings"
	"time"
)

func (s *AppsStore) CreateDynamicAppFollowup(ctx context.Context, work workdata.Work, input dynamicdata.Followup, task schedulesdata.Task) (schedulesdata.Task, error) {
	if work.Kind != workdata.KindChat || work.Scheduled || task.ID == "" ||
		task.MaxRuns > 0 && task.Cron == "" ||
		!dynamicdata.ValidVersion(input.Version) ||
		(input.Target != dynamicdata.FollowupCurrent && input.Target != dynamicdata.FollowupPrimary) {
		return schedulesdata.Task{}, recorderr.ErrInvalid
	}
	if err := input.Call.Normalize(false); err != nil {
		return schedulesdata.Task{}, err
	}
	task.Text = strings.TrimSpace(task.Text)
	task.Mode, task.State = schedulesdata.TaskFollowup, "scheduled"
	task.SessionID = work.SessionID
	if task.Text == "" || len(task.Text) > 4096 || strings.ContainsRune(task.Text, 0) {
		return schedulesdata.Task{}, recorderr.ErrInvalid
	}
	if err := s.Rules.Schedules.Normalize(&task, time.Now()); err != nil {
		return schedulesdata.Task{}, recorderr.ErrInvalid
	}
	queryHash, err := input.Call.Fingerprint(input.Version)
	if err != nil {
		return schedulesdata.Task{}, err
	}
	due := task.Due
	if task.Cron != "" {
		due = time.Time{} // A later retry must retain the originally scheduled occurrence.
	}
	definition, err := json.Marshal(struct {
		AppID, Target, Text, Cron, Zone string
		Due                             time.Time
		Query                           [sha256.Size]byte
		MaxRuns                         int64 `json:",omitempty"`
	}{
		AppID: input.AppID, Target: input.Target, Text: task.Text,
		Cron: task.Cron, Zone: task.TimeZone, Due: due, Query: queryHash, MaxRuns: task.MaxRuns,
	})
	if err != nil {
		return schedulesdata.Task{}, err
	}
	fingerprint := sha256.Sum256(definition)
	err = s.Write(ctx, func(tx *common.Tx) error {
		if err := requireDynamicAppForegroundWork(ctx, tx, work); err != nil {
			return err
		}
		var previous []byte
		var originWork, originSession string
		err := tx.QueryRowContext(ctx, `SELECT unhex(followup_sha256),origin_work_id,origin_session_id
			FROM active_app_followups WHERE job_id=?1`, task.ID).Scan(&previous, &originWork, &originSession)
		if err == nil {
			if !bytes.Equal(previous, fingerprint[:]) || originWork != work.ID || originSession != work.SessionID {
				return recorderr.ErrConflict
			}
			task, err = transaction.ScanTask(tx.QueryRowContext(ctx, transaction.TaskSelect+" WHERE j.job_id=?1", task.ID))
			return transaction.Missing(err)
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if task.Cron == "" && !task.Due.After(time.Now()) {
			return recorderr.ErrInvalid
		}
		app, err := DynamicSnapshot(ctx, tx, input.AppID)
		if err != nil {
			return err
		}
		if app.Version != input.Version {
			return dynamicdata.ErrPublicationChanged
		}
		if !slices.Contains(app.Definition.Queries, input.Call.Name) {
			return dynamicdata.ErrOperationMissing
		}
		task.SessionID = work.SessionID
		if input.Target == dynamicdata.FollowupPrimary {
			primary, err := transaction.ScanSession(tx.QueryRowContext(ctx, transaction.PrimarySessionQuery))
			if err != nil {
				return transaction.Missing(err)
			}
			task.SessionID = primary.ID
		}
		// The ordinary task may appear in another chat; the scoped source below
		// records the creating work even when that is not the delivery chat.
		task.CreatedByWorkID = ""
		if task.SessionID == work.SessionID {
			task.CreatedByWorkID = work.ID
		}
		if err := transaction.RequireOpenSession(ctx, tx, task.SessionID); err != nil {
			return err
		}
		if err := transaction.InsertTask(ctx, tx, task); err != nil {
			return err
		}
		var storedArgs json.RawMessage
		if err := tx.QueryRowContext(ctx, `INSERT INTO app_followups
			(job_id,app_id,publication_id,query_name,args_json,origin_work_id,origin_session_id,followup_sha256)
			VALUES (?1,?2,?3,?4,?5,?6,?7,?8) RETURNING args_json`, task.ID, app.ID, app.Version, input.Call.Name, common.JsonBind(input.Call.Args), work.ID, work.SessionID, common.SHA256Bind(fingerprint[:])).Scan(common.JsonInto(&storedArgs)); err != nil {
			return err
		}
		if _, err := storedDynamicCall(input.Call.Name, "", storedArgs); err != nil {
			return err
		}
		task, err = transaction.ScanTask(tx.QueryRowContext(ctx, transaction.TaskSelect+" WHERE j.job_id=?1", task.ID))
		if err != nil {
			return err
		}
		return transaction.AppendTaskUpdate(ctx, tx, task)
	})
	if err != nil {
		return schedulesdata.Task{}, err
	}
	return task, nil
}

func (s *AppsStore) ScheduledDynamicAppEvidence(ctx context.Context, work workdata.Work) (*dynamicdata.FollowupEvidence, error) {
	if !work.Scheduled || work.Kind != workdata.KindResearch {
		return nil, nil
	}
	var evidence dynamicdata.FollowupEvidence
	var args json.RawMessage
	err := s.Pool.QueryRowContext(ctx, `SELECT f.app_id,f.publication_id,f.query_name,f.args_json
		FROM job_runs r
		JOIN active_app_followups f USING(job_id)
		JOIN active_job_inputs i USING(job_id)
		WHERE r.request_id=?1 AND i.session_id=?2 AND r.status='running'`,
		work.ID, work.SessionID).Scan(&evidence.AppID, &evidence.Version, &evidence.Query, common.JsonInto(&args))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	call, err := storedDynamicCall(evidence.Query, "", args)
	if err != nil {
		return nil, err
	}
	reply, err := s.QueryDynamicApp(ctx, evidence.AppID, evidence.Version, call)
	if err != nil {
		return nil, err
	}
	evidence.Revision, evidence.Data = reply.Revision, reply.Data
	return &evidence, nil
}
