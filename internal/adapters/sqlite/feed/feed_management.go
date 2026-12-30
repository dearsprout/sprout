package feed

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	feeddata "github.com/dearsprout/sprout/internal/features/feed/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	"slices"
	"time"
)

func feedOperationDigest(input any) ([32]byte, error) {
	data, err := json.Marshal(input)
	return sha256.Sum256(data), err
}

func replayFeedOperation[T any](ctx context.Context, tx *common.Tx, id, kind string, input any, result *T) (bool, error) {
	if id == "" {
		return false, nil
	}
	var storedKind string
	var storedDigest, response []byte
	err := tx.QueryRowContext(ctx, `SELECT kind,unhex(input_sha256),result_json FROM feed_operations WHERE operation_id=?1`, id).
		Scan(&storedKind, &storedDigest, &response)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	digest, err := feedOperationDigest(input)
	if err != nil {
		return false, err
	}
	if storedKind != kind || !bytes.Equal(storedDigest, digest[:]) {
		return false, recorderr.ErrConflict
	}
	var stable T
	if err := json.Unmarshal(response, &stable); err != nil {
		return false, err
	}
	*result = stable
	return true, nil
}

func recordFeedOperation(ctx context.Context, tx *common.Tx, id, kind string, input, result any) error {
	if id == "" {
		return nil
	}
	digest, err := feedOperationDigest(input)
	if err != nil {
		return err
	}
	response, err := json.Marshal(result)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO feed_operations(operation_id,kind,input_sha256,result_json) VALUES(?1,?2,?3,?4)`,
		id, kind, common.SHA256Bind(digest[:]), string(response))
	return err
}

func (s *FeedStore) PatchFeedPost(ctx context.Context, id string, input feeddata.PatchPost) (feeddata.Post, error) {
	var post feeddata.Post
	input, err := input.Normalize()
	if err != nil || !feeddata.ValidID(id) {
		return post, recorderr.ErrInvalid
	}
	operation := struct {
		PostID string
		Patch  feeddata.PatchPost
	}{id, input}
	err = s.Write(ctx, func(tx *common.Tx) error {
		var err error
		post, err = transaction.ReadFeedPost(tx.QueryRowContext(ctx, transaction.FeedPostSelect+` WHERE p.post_id=?1`, id))
		if err != nil {
			return err
		}
		if replayed, err := replayFeedOperation(ctx, tx, input.ID, "patch_post", operation, &post); err != nil || replayed {
			return err
		}
		if !input.Matches(post.PostRevision) {
			return recorderr.ErrConflict
		}
		title, body := post.Title, post.Body
		if input.Title != nil {
			title = *input.Title
		}
		if input.Body != nil {
			body = *input.Body
		}
		if title != post.Title || body != post.Body {
			revision, err := transaction.AppendFeedEvent(ctx, tx, "post_changed", id, "")
			if err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `UPDATE feed_posts SET title=?2,body=?3,revision=?4 WHERE post_id=?1`,
				id, title, body, revision); err != nil {
				return err
			}
			post.Title, post.Body, post.PostRevision = title, body, revision
		}
		return recordFeedOperation(ctx, tx, input.ID, "patch_post", operation, post)
	})
	return post, err
}

func (s *FeedStore) DeleteFeedPost(ctx context.Context, id string, mutation feeddata.Mutation) error {
	if !feeddata.ValidID(id) || !mutation.Valid() {
		return recorderr.ErrInvalid
	}
	operation := struct {
		PostID   string
		Mutation feeddata.Mutation
	}{id, mutation}
	var result feeddata.MutationResult
	return s.Write(ctx, func(tx *common.Tx) error {
		if replayed, err := replayFeedOperation(ctx, tx, mutation.ID, "delete_post", operation, &result); err != nil || replayed {
			return err
		}
		var deleted bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM feed_posts WHERE post_id=?1 AND deleted_at IS NOT NULL UNION ALL SELECT 1 FROM feed_continuation_receipts WHERE post_id=?1 AND deleted_at IS NOT NULL)`, id).Scan(&deleted); err != nil {
			return err
		}
		if deleted {
			// A DELETE without a revision is naturally idempotent.
			if mutation.ExpectedRevision != nil {
				return recorderr.ErrConflict
			}
			return recordFeedOperation(ctx, tx, mutation.ID, "delete_post", operation, result)
		}
		revision, err := feedVisiblePostRevision(ctx, tx, id)
		if err != nil {
			return err
		}
		if !mutation.Matches(revision) {
			return recorderr.ErrConflict
		}
		if _, err := tx.ExecContext(ctx, `UPDATE feed_posts SET deleted_at=utc_now() WHERE post_id=?1`, id); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE feed_continuation_receipts SET deleted_at=utc_now() WHERE post_id=?1`, id); err != nil {
			return err
		}
		result.Revision, err = transaction.AppendFeedEvent(ctx, tx, "post_deleted", id, "")
		if err != nil {
			return err
		}
		return recordFeedOperation(ctx, tx, mutation.ID, "delete_post", operation, result)
	})
}

func feedVisiblePostRevision(ctx context.Context, tx *common.Tx, id string) (int64, error) {
	var revision int64
	err := tx.QueryRowContext(ctx, `SELECT revision FROM active_feed_posts WHERE post_id=?1
		UNION ALL SELECT 0 FROM feed_continuation_receipts r JOIN feed_continuation_batches b USING(batch_id)
		WHERE r.post_id=?1 AND b.expires_at>utc_now()
		AND NOT EXISTS(SELECT 1 FROM active_feed_posts p WHERE p.post_id=r.post_id)
		AND r.deleted_at IS NULL`, id).Scan(&revision)
	return revision, transaction.Missing(err)
}

func (s *FeedStore) MarkFeedSeen(ctx context.Context, input feeddata.SeenRequest) (feeddata.MutationResult, error) {
	var result feeddata.MutationResult
	input, err := input.Normalize()
	if err != nil {
		return result, err
	}
	err = s.Write(ctx, func(tx *common.Tx) error {
		if replayed, err := replayFeedOperation(ctx, tx, input.ID, "mark_seen", input, &result); err != nil || replayed {
			return err
		}
		rows, err := tx.QueryContext(ctx, `WITH requested AS (SELECT value AS post_id FROM json_each(?1)),
			visible AS (SELECT p.post_id FROM active_feed_posts p JOIN requested USING(post_id)
				UNION SELECT r.post_id FROM feed_continuation_receipts r JOIN requested USING(post_id)
				JOIN feed_continuation_batches b USING(batch_id) WHERE b.expires_at>utc_now()
				AND r.deleted_at IS NULL)
 SELECT q.post_id,v.post_id IS NOT NULL,a.post_id IS NULL FROM requested q
 LEFT JOIN visible v USING(post_id) LEFT JOIN feed_post_reads a USING(post_id)`, common.JsonArray(input.PostIDs))
		if err != nil {
			return err
		}
		type seenPost struct {
			ID      string
			Visible bool
			Added   bool
		}
		posts, err := common.CollectRows(rows, func(row common.Scanner) (seenPost, error) {
			var v seenPost
			err := row.Scan(&v.ID, &v.Visible, &v.Added)
			return v, err
		})
		if err != nil {
			return err
		}
		for _, post := range posts {
			if !post.Visible {
				return recorderr.ErrNotFound
			}
			if post.Added {
				if _, err := tx.ExecContext(ctx, `INSERT INTO feed_post_reads(post_id) VALUES(?1)`, post.ID); err != nil {
					return err
				}
				result.Revision, err = transaction.AppendFeedEvent(ctx, tx, "post_seen", post.ID, "")
				if err != nil {
					return err
				}
			}
		}
		if result.Revision == 0 {
			if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(revision),0) FROM feed_events`).Scan(&result.Revision); err != nil {
				return err
			}
		}
		return recordFeedOperation(ctx, tx, input.ID, "mark_seen", input, result)
	})
	return result, err
}

func (s *FeedStore) ReorderFeed(ctx context.Context, input feeddata.OrderRequest) (feeddata.MutationResult, error) {
	var result feeddata.MutationResult
	if !input.Valid() {
		return result, recorderr.ErrInvalid
	}
	err := s.Write(ctx, func(tx *common.Tx) error {
		if replayed, err := replayFeedOperation(ctx, tx, input.ID, "reorder", input, &result); err != nil || replayed {
			return err
		}
		var snapshotRevision, sortRevision int64
		if err := tx.QueryRowContext(ctx, feedSnapshotRevisions).Scan(&snapshotRevision, &result.Revision, &sortRevision); err != nil {
			return err
		}
		if !input.Matches(result.Revision) {
			return recorderr.ErrConflict
		}
		rows, err := tx.QueryContext(ctx, `SELECT p.post_id,`+transaction.FeedPostOrder+` FROM active_feed_posts p
			WHERE p.post_id IN (SELECT value FROM json_each(?1)) ORDER BY COALESCE(p.sort_at,p.published_at) DESC,COALESCE(p.sort_post_id,p.post_id) DESC`, common.JsonArray(input.PostIDs))
		if err != nil {
			return err
		}
		type postSlot struct {
			PostID string
			At     time.Time
			SlotID string
		}
		slots, err := common.CollectRows(rows, func(row common.Scanner) (postSlot, error) {
			var v postSlot
			err := row.Scan(&v.PostID, common.TimeInto(&v.At), &v.SlotID)
			return v, err
		})
		if err != nil {
			return err
		}
		if len(slots) != len(input.PostIDs) {
			return recorderr.ErrNotFound
		}
		current := make([]string, len(slots))
		times := make([]time.Time, len(slots))
		slotIDs := make([]string, len(slots))
		for i, slot := range slots {
			current[i], times[i], slotIDs[i] = slot.PostID, slot.At, slot.SlotID
		}
		if !slices.Equal(input.PostIDs, current) {
			// Permute only the selected publication slots. New posts and other
			// pages keep their positions, and the publication timestamps never change.
			if _, err := tx.ExecContext(ctx, `UPDATE feed_posts AS p SET sort_at=v.at,sort_post_id=v.slot_id
				FROM (SELECT j0.value AS post_id,j1.value AS at,j2.value AS slot_id FROM json_each(?1) j0 JOIN json_each(?2) j1 ON j1.key=j0.key JOIN json_each(?3) j2 ON j2.key=j0.key) AS v
				WHERE p.post_id=v.post_id`, common.JsonArray(input.PostIDs), common.JsonArray(times), common.JsonArray(slotIDs)); err != nil {
				return err
			}
			result.Revision, err = transaction.AppendFeedEvent(ctx, tx, "order_changed", "", "")
			if err != nil {
				return err
			}
		}
		return recordFeedOperation(ctx, tx, input.ID, "reorder", input, result)
	})
	return result, err
}

func (s *FeedStore) RegenerateFeed(ctx context.Context, id string, candidates []string, locale string) (feeddata.Run, error) {
	var run feeddata.Run
	if !feeddata.ValidID(id) || len(locale) > 128 {
		return run, recorderr.ErrInvalid
	}
	err := s.Write(ctx, func(tx *common.Tx) error {
		var workID string
		replayed, err := replayFeedOperation(ctx, tx, id, "regenerate", locale, &workID)
		if err != nil {
			return err
		}
		if !replayed {
			var revision int64
			if err := tx.QueryRowContext(ctx, `SELECT revision FROM feed_preferences WHERE singleton`).Scan(&revision); err != nil {
				return err
			}
			err := tx.QueryRowContext(ctx, `SELECT f.work_id FROM feed_runs f JOIN active_work_items w USING(work_id)
				WHERE w.status IN ('queued','running') AND f.trigger_kind IN ('regenerate','brief_changed','scheduled')
				AND (f.trigger_kind<>'scheduled' OR f.slot_id NOT LIKE 'pulse:%' AND f.slot_id NOT LIKE 'wire:%') AND f.prompt_revision=?1
				AND COALESCE(f.locale,'')=?2 ORDER BY w.created_at,f.work_id LIMIT 1`, revision, locale).Scan(&workID)
			if errors.Is(err, sql.ErrNoRows) {
				if len(candidates) == 0 {
					return workdata.ErrModelUnavailable
				}
				created, err := admitBackgroundFeed(ctx, tx, candidates, FeedAdmission{Trigger: feeddata.TriggerRegenerate, locale: locale})
				if err != nil {
					return err
				}
				if created == nil {
					return recorderr.ErrNotFound
				}
				workID = created.ID
				if _, err := tx.ExecContext(ctx, `UPDATE feed_preferences SET pending_revision=NULL,pending_locale=NULL
					WHERE singleton AND pending_revision=?1`, revision); err != nil {
					return err
				}
			} else if err != nil {
				return err
			}
			if err := recordFeedOperation(ctx, tx, id, "regenerate", locale, workID); err != nil {
				return err
			}
		}
		run, err = readFeedRun(tx.QueryRowContext(ctx, feedRunSelect+` WHERE f.work_id=?1`, workID))
		return err
	})
	return run, err
}
