package feed

import (
	"context"
	"database/sql"
	"slices"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	feeddata "github.com/dearsprout/sprout/internal/features/feed/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

const readingViewFields = `view_id,time_zone,is_ranked,revision,opened_at,expires_at`

func readFeedReadingView(row common.Scanner) (feeddata.ReadingView, error) {
	var view feeddata.ReadingView
	err := row.Scan(&view.ID, &view.TimeZone, &view.Ranked, &view.Revision, common.TimeInto(&view.OpenedAt), common.TimeInto(&view.ExpiresAt))
	view.OpenedAt, view.ExpiresAt = view.OpenedAt.UTC(), view.ExpiresAt.UTC()
	return view, transaction.Missing(err)
}

func (s *FeedStore) FeedReading(ctx context.Context, id string, after, newAfter int64, limit int) (feeddata.ReadingPage, error) {
	page := feeddata.ReadingPage{Posts: []feeddata.ReadingPost{}, NewPosts: []feeddata.ReadingPost{}}
	if !feeddata.ValidID(id) || after < 0 || newAfter < 0 || limit < 1 || limit > feeddata.MaxPage {
		return page, recorderr.ErrInvalid
	}
	tx, err := s.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return page, err
	}
	defer func() { _ = tx.Rollback() }()
	page.View, err = readFeedReadingView(tx.QueryRowContext(ctx, `SELECT `+readingViewFields+` FROM feed_reading_views
		WHERE view_id=?1 AND expires_at>utc_now()`, id))
	if err != nil {
		return page, err
	}
	var globalRevision, sortRevision int64
	if err := tx.QueryRowContext(ctx, feedSnapshotRevisions).Scan(&globalRevision, &page.OrderRevision, &sortRevision); err != nil {
		return page, err
	}
	positionRows, err := tx.QueryContext(ctx, `SELECT r.position,p.post_id FROM feed_reading_positions r
		JOIN active_feed_posts p USING(post_id)
		WHERE r.view_id=?1 AND r.position>?2 ORDER BY r.position LIMIT ?3`, id, after, limit+1)
	if err != nil {
		return page, err
	}
	var hasMore bool
	page.Posts, page.NextAfter, hasMore, err = feedReadingPosts(ctx, tx, positionRows, page.View.TimeZone, limit)
	if err != nil {
		return page, err
	}
	page.NewThrough = max(page.View.Revision, newAfter)
	newRows, err := tx.QueryContext(ctx, `SELECT e.revision,p.post_id FROM feed_events e JOIN active_feed_posts p USING(post_id)
		WHERE e.kind='post_published' AND e.revision>?1 AND NOT EXISTS(
			SELECT 1 FROM feed_reading_positions r WHERE r.view_id=?2 AND r.post_id=e.post_id)
		ORDER BY e.revision LIMIT ?3`, page.NewThrough, id, limit)
	if err != nil {
		return page, err
	}
	var through int64
	page.NewPosts, through, _, err = feedReadingPosts(ctx, tx, newRows, page.View.TimeZone, limit)
	if err != nil {
		return page, err
	}
	page.NewThrough = max(page.NewThrough, through)
	if !hasMore {
		page.NextAfter = 0
	}
	return page, tx.Commit()
}

func feedReadingPosts(ctx context.Context, tx *common.Tx, rows *sql.Rows, zone string, limit int) ([]feeddata.ReadingPost, int64, bool, error) {
	type key struct {
		Position int64
		PostID   string
	}
	keys, err := common.CollectRows(rows, func(row common.Scanner) (key, error) {
		var v key
		err := row.Scan(&v.Position, &v.PostID)
		return v, err
	})
	if err != nil {
		return nil, 0, false, err
	}
	if len(keys) == 0 {
		return []feeddata.ReadingPost{}, 0, false, nil
	}
	hasMore := len(keys) > limit
	keys = keys[:min(len(keys), limit)]
	ids := make([]string, len(keys))
	for i, key := range keys {
		ids[i] = key.PostID
	}
	byID, err := visibleFeedPosts(ctx, tx, ids)
	if err != nil {
		return nil, 0, false, err
	}
	location, err := time.LoadLocation(zone)
	if err != nil {
		return nil, 0, false, err
	}
	result := make([]feeddata.ReadingPost, 0, len(keys))
	for _, key := range keys {
		post := byID[key.PostID]
		result = append(result, feeddata.ReadingPost{Post: post, LocalDay: post.PublishedAt.In(location).Format(time.DateOnly)})
	}
	return result, keys[len(keys)-1].Position, hasMore, nil
}

// MoveFeedInReading uses the order the reader saw on the selected local day.
// New arrivals have no frozen position and keep their publication slots.
func (s *FeedStore) MoveFeedInReading(ctx context.Context, viewID string, input feeddata.ReadingMove) (feeddata.MutationResult, error) {
	var result feeddata.MutationResult
	if !feeddata.ValidID(viewID) || !input.Valid() {
		return result, recorderr.ErrInvalid
	}
	operation := struct {
		ViewID string
		Move   feeddata.ReadingMove
	}{viewID, input}
	err := s.Write(ctx, func(tx *common.Tx) error {
		if replayed, err := replayFeedOperation(ctx, tx, input.ID, "reading_move", operation, &result); err != nil || replayed {
			return err
		}
		var globalRevision, sortRevision int64
		if err := tx.QueryRowContext(ctx, feedSnapshotRevisions).Scan(&globalRevision, &result.Revision, &sortRevision); err != nil {
			return err
		}
		if !input.Matches(result.Revision) {
			return recorderr.ErrConflict
		}
		var zone string
		var published common.Time
		err := tx.QueryRowContext(ctx, `SELECT v.time_zone,p.published_at
			FROM feed_reading_views v JOIN feed_reading_positions r USING(view_id)
			JOIN active_feed_posts p ON p.post_id=r.post_id
			WHERE v.view_id=?1 AND p.post_id=?2 AND v.expires_at>utc_now()`, viewID, input.PostID).Scan(&zone, &published)
		if err != nil {
			return transaction.Missing(err)
		}
		location, err := time.LoadLocation(zone)
		if err != nil {
			return err
		}
		local := published.In(location)
		start := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, location)
		rows, err := tx.QueryContext(ctx, `SELECT p.post_id,COALESCE(p.sort_at,p.published_at),COALESCE(p.sort_post_id,p.post_id),r.position
			FROM feed_reading_positions r JOIN active_feed_posts p ON p.post_id=r.post_id
			WHERE r.view_id=?1 AND julianday(p.published_at)>=julianday(?2) AND julianday(p.published_at)<julianday(?3)
			ORDER BY r.position`, viewID, common.TimeBind(start.UTC()), common.TimeBind(start.AddDate(0, 0, 1).UTC()))
		if err != nil {
			return err
		}
		type slot struct {
			ID       string
			At       time.Time
			Key      string
			Position int64
		}
		slots, err := common.CollectRows(rows, func(row common.Scanner) (slot, error) {
			var v slot
			var at common.Time
			err := row.Scan(&v.ID, &at, &v.Key, &v.Position)
			v.At = at.Time
			return v, err
		})
		if err != nil {
			return err
		}
		if input.Position > len(slots) {
			return recorderr.ErrInvalid
		}
		ids := make([]string, 0, len(slots))
		positions := make([]int64, 0, len(slots))
		for _, slot := range slots {
			positions = append(positions, slot.Position)
			if slot.ID != input.PostID {
				ids = append(ids, slot.ID)
			}
		}
		ids = slices.Insert(ids, input.Position-1, input.PostID)
		// Preserve the day's existing slot timestamps. Applying the frozen
		// view's permutation makes the manual order survive the next visit.
		slices.SortFunc(slots, func(a, b slot) int {
			if at := b.At.Compare(a.At); at != 0 {
				return at
			}
			if a.Key > b.Key {
				return -1
			}
			if a.Key < b.Key {
				return 1
			}
			return 0
		})
		clock, keys := make([]time.Time, len(slots)), make([]string, len(slots))
		for i, slot := range slots {
			clock[i], keys[i] = slot.At, slot.Key
		}
		if _, err := tx.ExecContext(ctx, `UPDATE feed_posts AS p SET sort_at=v.at,sort_post_id=v.slot_id
			FROM (SELECT j0.value AS post_id,j1.value AS at,j2.value AS slot_id FROM json_each(?1) j0 JOIN json_each(?2) j1 ON j1.key=j0.key JOIN json_each(?3) j2 ON j2.key=j0.key) AS v
			WHERE p.post_id=v.post_id`, common.JsonArray(ids), common.JsonArray(clock), common.JsonArray(keys)); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM feed_reading_positions
			WHERE view_id=?1 AND position IN (SELECT value FROM json_each(?2))`, viewID, common.JsonArray(positions)); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO feed_reading_positions(view_id,position,post_id)
			SELECT ?1,p.position,p.id FROM (SELECT j0.value AS position,j1.value AS id FROM json_each(?2) j0 JOIN json_each(?3) j1 ON j1.key=j0.key) AS p`, viewID, common.JsonArray(positions), common.JsonArray(ids)); err != nil {
			return err
		}
		result.Revision, err = transaction.AppendFeedEvent(ctx, tx, "order_changed", "", "")
		if err != nil {
			return err
		}
		return recordFeedOperation(ctx, tx, input.ID, "reading_move", operation, result)
	})
	return result, err
}
