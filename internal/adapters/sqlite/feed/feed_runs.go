package feed

import (
	"context"
	"database/sql"
	"errors"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	feeddata "github.com/dearsprout/sprout/internal/features/feed/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

const feedTriggerSQL = `f.trigger_kind`

const feedRunSelect = `SELECT f.work_id,w.session_id,w.status,COALESCE(p.ids->>0,''),COALESCE(w.terminal_reason,''),w.created_at,w.updated_at,
	` + feedTriggerSQL + `,f.prompt_revision,p.ids,f.is_closed_empty,f.terminal_reason,f.stage_metrics_json,COALESCE(e.payload_json->'$.feed.warnings','[]'),
	CASE WHEN w.status NOT IN ('queued','running') THEN 'settled'
		WHEN w.status='queued' THEN 'queued'
		WHEN e.payload_json->>'$.publication' IS NOT NULL THEN 'publication'
		WHEN e.payload_json ->'$.feed.written'='true' THEN 'editorial'
		WHEN e.payload_json ->'$.feed.researched'='true' THEN 'writing'
		WHEN e.payload_json ->'$.feed.picked'='true' THEN 'reporting'
		WHEN e.payload_json ->'$.feed.tastePrepared'='true' THEN 'assignment'
		WHEN e.payload_json->'feed' IS NULL THEN 'preparation'
		ELSE 'preparation' END
	FROM feed_runs f JOIN active_work_items w USING(work_id)
	LEFT JOIN (SELECT work_id,payload_json FROM work_records WHERE domain='feed') e USING(work_id)
	LEFT JOIN (SELECT owner_id,json_group_array(post_id ORDER BY position) AS ids FROM (SELECT post_id,position,feed_work_id AS owner_id FROM active_feed_posts UNION SELECT post_id,position,edition_work_id AS owner_id FROM active_feed_posts WHERE edition_work_id IS NOT NULL) GROUP BY owner_id) p ON p.owner_id=f.work_id`

func readFeedRun(row common.Scanner) (feeddata.Run, error) {
	var run feeddata.Run
	var empty bool
	err := row.Scan(&run.ID, &run.SessionID, &run.State, &run.PostID, &run.Error, common.TimeInto(&run.CreatedAt), common.TimeInto(&run.UpdatedAt), &run.Trigger, &run.PromptRevision, common.JsonInto(&run.PostIDs), &empty, &run.TerminalReason, common.JsonInto(&run.StageMetrics), common.JsonInto(&run.Warnings), &run.Stage)
	if run.State == "completed" {
		run.State = "ready"
		if empty {
			run.State = "empty"
		}
	}
	run.CreatedAt, run.UpdatedAt = run.CreatedAt.UTC(), run.UpdatedAt.UTC()
	return run, transaction.Missing(err)
}

func (s *FeedStore) FeedRuns(ctx context.Context) ([]feeddata.Run, error) {
	rows, err := s.Pool.QueryContext(ctx, feedRunSelect+`
		ORDER BY (w.status IN ('queued','running')) DESC,w.updated_at DESC,f.work_id DESC LIMIT 25`)
	if err != nil {
		return nil, err
	}
	return common.CollectRows(rows, func(row common.Scanner) (feeddata.Run, error) { return readFeedRun(row) })
}

func (s *FeedStore) SubmitFeedRun(ctx context.Context, input feeddata.RunRequest) (feeddata.Run, error) {
	if input.ID == "" {
		input.ID = recorderr.NewID()
	}
	input, err := feeddata.NormalizeRequest(input)
	var run feeddata.Run
	if err != nil {
		return run, err
	}
	err = s.Write(ctx, func(tx *common.Tx) error {
		var err error
		run, err = SubmitFeedRun(ctx, tx, input, FeedAdmission{Trigger: feeddata.TriggerManual})
		return err
	})
	return run, err
}

type FeedAdmission struct {
	Trigger       string
	scheduledSlot string
	visitDay      string
	locale        string
}

func SubmitFeedRun(ctx context.Context, tx *common.Tx, input feeddata.RunRequest, admission FeedAdmission) (feeddata.Run, error) {
	var existingURL, existingImage string
	var existing FeedAdmission
	err := tx.QueryRowContext(ctx, `SELECT COALESCE(source_url,''),COALESCE(image_artifact_id,''),`+feedTriggerSQL+`,
		COALESCE(slot_id,''),COALESCE(visit_date,''),COALESCE(locale,'')
		FROM feed_runs f WHERE work_id=?1`, input.ID).Scan(&existingURL, &existingImage,
		&existing.Trigger, &existing.scheduledSlot, &existing.visitDay, &existing.locale)
	exists := err == nil
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return feeddata.Run{}, err
	}
	if exists && (input.SourceURL != existingURL || input.ImageArtifactID != existingImage || admission != existing) {
		return feeddata.Run{}, recorderr.ErrConflict
	}
	if !exists {
		if err := allowFeedGeneration(ctx, tx); err != nil {
			return feeddata.Run{}, err
		}
	}
	if !exists && input.ImageArtifactID != "" {
		var valid bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM active_artifacts
			WHERE session_id=?1 AND artifact_id=?2 AND deleted_at IS NULL
			AND media_type IN ('image/png','image/jpeg'))`, input.SessionID, input.ImageArtifactID).Scan(&valid); err != nil {
			return feeddata.Run{}, err
		}
		if !valid {
			return feeddata.Run{}, recorderr.ErrNotFound
		}
	}
	var work workdata.Work
	if err := transaction.Submit(ctx, tx, workdata.Submission{ID: input.ID, SessionID: input.SessionID, Kind: feeddata.WorkKind,
		Text: input.Instruction, Model: input.Model, ParentID: input.ParentWorkID, ModelRequest: input.ModelRequest}, &work); err != nil {
		return feeddata.Run{}, err
	}
	if !exists {
		coverage, feedback, feedbackRevision, err := SnapshotFeedInputs(ctx, tx, admission.Trigger)
		if err != nil {
			return feeddata.Run{}, err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO feed_runs
			(work_id,prompt_snapshot,source_url,image_artifact_id,trigger_kind,slot_id,visit_date,locale,prompt_revision,
			 coverage_snapshot_json,feedback_snapshot_json,feedback_revision)
			SELECT ?1,prompt,NULLIF(?2,''),NULLIF(?3,''),?4,NULLIF(?5,''),NULLIF(?6,''),NULLIF(?7,''),revision,?8,?9,?10
			FROM feed_preferences WHERE singleton`,
			input.ID, input.SourceURL, input.ImageArtifactID, admission.Trigger, admission.scheduledSlot,
			admission.visitDay, admission.locale, common.JsonBind(coverage), common.JsonBind(feedback), feedbackRevision); err != nil {
			return feeddata.Run{}, err
		}
		if _, err := transaction.AppendFeedEvent(ctx, tx, "run_changed", "", input.ID); err != nil {
			return feeddata.Run{}, err
		}
	}
	return readFeedRun(tx.QueryRowContext(ctx, feedRunSelect+` WHERE f.work_id=?1`, input.ID))
}
