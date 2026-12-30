package feed

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	feeddata "github.com/dearsprout/sprout/internal/features/feed/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	runtimejob "github.com/dearsprout/sprout/internal/runtime/job"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func (s *FeedStore) QueueFeedWire(ctx context.Context, request feeddata.WireRequest, candidates []string) (feeddata.WireBatch, error) {
	if !feeddata.ValidID(request.ID) || len(request.Locale) > 128 {
		return feeddata.WireBatch{}, recorderr.ErrInvalid
	}
	batch := feeddata.WireBatch{ID: request.ID}
	err := s.Write(ctx, func(tx *common.Tx) error {
		if err := pruneFeedWire(ctx, tx); err != nil {
			return err
		}
		var locale string
		var durable bool
		err := tx.QueryRowContext(ctx, `SELECT b.locale,b.protocol_version=2,
			CASE WHEN b.finished_at IS NOT NULL THEN 'finished' WHEN b.started_at IS NOT NULL THEN 'running' ELSE 'queued' END,
			COALESCE(b.reason,''),(SELECT count(*) FROM feed_continuation_receipts WHERE batch_id=b.batch_id)
			FROM feed_continuation_batches b WHERE b.batch_id=?1`, request.ID).
			Scan(&locale, &durable, &batch.Status, &batch.Reason, &batch.Units)
		if err == nil {
			if !durable || locale != request.Locale {
				return recorderr.ErrConflict
			}
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		control, err := readFeedControls(ctx, tx)
		if err != nil {
			return err
		}
		var busy bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM feed_continuation_batches WHERE finished_at IS NULL)`).Scan(&busy); err != nil {
			return err
		}
		if busy {
			batch.Status = "busy"
			return nil
		}
		if err := trimFinishedWire(ctx, tx); err != nil {
			return err
		}
		var sessionID string
		err = tx.QueryRowContext(ctx, transaction.FeedPrimaryQuery).Scan(&sessionID)
		if errors.Is(err, sql.ErrNoRows) || err == nil && (len(candidates) == 0 || control.Disabled) {
			batch.Status, batch.Reason = "finished", "source_unavailable"
			_, err := tx.ExecContext(ctx, `INSERT INTO feed_continuation_batches
				(batch_id,prompt_revision,locale,plan_json,lease_expires_at,expires_at,finished_at,reason,protocol_version)
				SELECT ?1,revision,?2,'{}',utc_now(),(strftime('%Y-%m-%d %H:%M:%f', 'now', (+?3/1000.0) || ' seconds') || '000000+00:00'),
					utc_now(),'source_unavailable',2
				FROM feed_preferences WHERE singleton`, request.ID, request.Locale, feeddata.WireRetention.Milliseconds())
			return err
		}
		if err != nil {
			return err
		}
		plan, revision, err := feedWirePlan(ctx, tx, request.Locale, candidates)
		if err != nil {
			return err
		}
		var work workdata.Work
		if err := transaction.Submit(ctx, tx, workdata.Submission{ID: recorderr.NewID(), SessionID: sessionID, Kind: feeddata.WireWorkKind, Model: plan.Model}, &work); err != nil {
			return err
		}

		_, err = tx.ExecContext(ctx, `INSERT INTO feed_continuation_batches (batch_id,prompt_revision,locale,plan_json,lease_expires_at,expires_at,work_id,protocol_version)
			VALUES (?1,?2,?3,?4,(strftime('%Y-%m-%d %H:%M:%f', 'now', (+?5/1000.0) || ' seconds') || '000000+00:00'),(strftime('%Y-%m-%d %H:%M:%f', 'now', (+?6/1000.0) || ' seconds') || '000000+00:00'),?7,2)`,
			request.ID, revision, request.Locale, common.JsonBind(plan), feeddata.WireQueueBudget.Milliseconds(), feeddata.WireRetention.Milliseconds(), work.ID)
		batch.Status = "queued"
		return err
	})
	return batch, err
}

func pruneFeedWire(ctx context.Context, tx *common.Tx) error {
	if err := transaction.ExpireFeedWireJobs(ctx, tx); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `DELETE FROM feed_continuation_batches WHERE finished_at IS NOT NULL AND expires_at<=utc_now()`)
	return err
}

func trimFinishedWire(ctx context.Context, tx *common.Tx) error {
	_, err := tx.ExecContext(ctx, `DELETE FROM feed_continuation_batches WHERE batch_id IN (
		SELECT batch_id FROM feed_continuation_batches WHERE finished_at IS NOT NULL
		ORDER BY created_at DESC,batch_id DESC LIMIT -1 OFFSET ?1)`, feeddata.MaxWireBatches-1)
	return err
}

func (s *FeedStore) FeedWireJob(ctx context.Context, work workdata.Work) (feeddata.WireJob, error) {
	var job feeddata.WireJob
	var current bool
	err := s.Pool.QueryRowContext(ctx, `SELECT b.plan_json,b.run_expires_at,
		b.prompt_revision=(SELECT revision FROM feed_preferences WHERE singleton),
		(SELECT count(*) FROM feed_continuation_receipts WHERE batch_id=b.batch_id)
		FROM feed_continuation_batches b JOIN active_work_items w USING(work_id) JOIN work_executions e USING(work_id)
		WHERE work_id=?1 AND w.status='running' AND w.lease_owner_id=?2 AND e.generation=?3 AND e.lease_expires_at>utc_now() AND b.protocol_version=2 AND b.finished_at IS NULL`,
		work.ID, work.Owner, work.Generation).Scan(common.JsonInto(&job.Plan), common.TimeInto(&job.Deadline), &current, &job.Units)
	if errors.Is(err, sql.ErrNoRows) {
		return job, runtimejob.ErrLease
	}
	if err != nil {
		return job, err
	}
	if !current {
		job.Reason = "interrupted"
		return job, nil
	}
	rows, err := s.Pool.QueryContext(ctx, `SELECT r.title,COALESCE(r.category,''),r.normalized_source_url,r.published_at,r.body_sha256,substr(r.body,1,400)
		FROM feed_continuation_receipts r JOIN feed_continuation_batches b USING(batch_id)
		WHERE r.deleted_at IS NULL AND r.normalized_source_url IS NOT NULL AND b.expires_at>utc_now()
		ORDER BY r.published_at DESC, r.post_id DESC LIMIT 40`)
	if err != nil {
		return job, err
	}
	defer rows.Close()
	job.Plan.PriorBodies = make(map[string][]string)
	for rows.Next() {
		var item feeddata.Coverage
		var bodyDigest string
		if err := rows.Scan(&item.Title, &item.Category, &item.SourceURL, common.TimeInto(&item.PublishedAt), &bodyDigest, &item.Summary); err != nil {
			return job, err
		}
		job.Plan.PriorBodies[item.SourceURL] = append(job.Plan.PriorBodies[item.SourceURL], bodyDigest)
		if len(job.Plan.Feed.Coverage) < 80 {
			job.Plan.Feed.Coverage = append(job.Plan.Feed.Coverage, item)
		}
	}
	return job, rows.Err()
}

func (s *FeedStore) AppendFeedWireJob(ctx context.Context, work workdata.Work, published feeddata.WireDraft) error {
	raw, err := json.Marshal(published.Draft)
	if err != nil {
		return err
	}
	draft, err := s.Rules.Feed.ParseDraft(string(raw))
	if err != nil {
		return err
	}
	digest, err := hex.DecodeString(published.BodyDigest)
	if err != nil || len(digest) != sha256.Size || published.SourceKey != feeddata.WireSourceKey(draft.SourceURL) {
		return recorderr.ErrInvalid
	}
	icon := s.Rules.Feed.ResolveIcon("", draft)
	fingerprint := sha256.Sum256([]byte(draft.Title + "\x00" + draft.Body))
	return s.Write(ctx, func(tx *common.Tx) error {
		if _, err := transaction.AssertLease(ctx, tx, work); err != nil {
			return err
		}
		var id string
		err := tx.QueryRowContext(ctx, `SELECT batch_id FROM feed_continuation_batches
			WHERE work_id=?1 AND finished_at IS NULL AND run_expires_at>utc_now()
			AND prompt_revision=(SELECT revision FROM feed_preferences WHERE singleton)`, work.ID).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			return recorderr.ErrConflict
		}
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO feed_continuation_receipts (post_id,batch_id,position,title,body,why,category,source_url,story_sha256,normalized_source_url,body_sha256,editorial_json,icon)
			SELECT ?2,?1,next,?3,?4,?5,NULLIF(?6,''),NULLIF(?7,''),?8,?9,?10,?12,?13
			FROM (SELECT COALESCE(MAX(position)+1,0) AS next FROM feed_continuation_receipts WHERE batch_id=?1) positions
			WHERE next<?11 AND NOT EXISTS(SELECT 1 FROM feed_continuation_receipts r JOIN feed_continuation_batches b USING(batch_id)
				WHERE r.normalized_source_url=?9 AND r.body_sha256=?10 AND b.expires_at>utc_now())
			ON CONFLICT (batch_id,story_sha256) WHERE story_sha256 IS NOT NULL DO NOTHING`,
			id, "wire-"+recorderr.NewID(), draft.Title, draft.Body, draft.Why, draft.Category, draft.SourceURL,
			common.SHA256Bind(fingerprint[:]), published.SourceKey, published.BodyDigest, feeddata.MaxWireUnits, common.JsonBind(draft.Editorial), icon)
		return err
	})
}

func (s *FeedStore) FeedWireProgress(ctx context.Context, id string, after int) (feeddata.WireProgress, error) {
	tx, err := s.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return feeddata.WireProgress{}, err
	}
	defer func() { _ = tx.Rollback() }()
	progress := feeddata.WireProgress{WireBatch: feeddata.WireBatch{ID: id}, Receipts: []feeddata.WireReceipt{}}
	err = tx.QueryRowContext(ctx, `SELECT
		CASE WHEN b.finished_at IS NOT NULL THEN 'finished' WHEN b.started_at IS NOT NULL THEN 'running' ELSE 'queued' END,
		COALESCE(b.reason,''),(SELECT count(*) FROM feed_continuation_receipts r WHERE batch_id=b.batch_id AND `+transaction.FeedWirePostVisible+`)
		FROM feed_continuation_batches b WHERE b.batch_id=?1 AND b.protocol_version=2 AND b.expires_at>utc_now()`, id).
		Scan(&progress.Status, &progress.Reason, &progress.Units)
	if err != nil {
		return progress, transaction.Missing(err)
	}
	rows, err := tx.QueryContext(ctx, feedWirePostSelect+`,r.position`+feedWirePostFrom+
		` WHERE r.batch_id=?1 AND r.position>=?2 AND `+transaction.FeedWirePostVisible+` ORDER BY r.position`, id, after)
	if err != nil {
		return progress, err
	}
	progress.Receipts, err = common.CollectRows(rows, func(row common.Scanner) (feeddata.WireReceipt, error) {
		var position int
		post, err := readWirePostWith(row, &position)
		return feeddata.WireReceipt{Seq: position + 1, Post: post}, err
	})
	if err != nil {
		return progress, err
	}
	return progress, tx.Commit()
}
