package feed

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	feeddata "github.com/dearsprout/sprout/internal/features/feed/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func (s *FeedStore) FeedSnapshot(ctx context.Context, before *feeddata.Cursor, limit int) (feeddata.Snapshot, error) {
	return s.feedSnapshot(ctx, before, limit, "")
}

func (s *FeedStore) SearchFeed(ctx context.Context, before *feeddata.Cursor, limit int, query string) (feeddata.Snapshot, error) {
	query = strings.Join(strings.Fields(query), " ")
	if query == "" || !utf8.ValidString(query) || utf8.RuneCountInString(query) > 200 || strings.ContainsRune(query, 0) {
		return feeddata.Snapshot{}, recorderr.ErrInvalid
	}
	return s.feedSnapshot(ctx, before, limit, query)
}

func (s *FeedStore) feedSnapshot(ctx context.Context, before *feeddata.Cursor, limit int, query string) (feeddata.Snapshot, error) {
	if limit < 1 || limit > feeddata.MaxPage {
		return feeddata.Snapshot{}, recorderr.ErrInvalid
	}
	tx, err := s.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return feeddata.Snapshot{}, common.ReadError(ctx, "feed.begin", err)
	}
	defer func() { _ = tx.Rollback() }()
	snapshot := feeddata.Snapshot{Posts: []feeddata.Post{}}
	var sortRevision int64
	if err := tx.QueryRowContext(ctx, feedSnapshotRevisions+`,(SELECT time_zone FROM feed_schedule WHERE singleton)`).
		Scan(&snapshot.Revision, &snapshot.OrderRevision, &sortRevision, &snapshot.TimeZone); err != nil {
		return feeddata.Snapshot{}, common.ReadError(ctx, "feed.revisions", err)
	}
	var at *time.Time
	var id string
	if before != nil {
		if before.OrderRevision == nil && sortRevision != 0 || before.OrderRevision != nil && *before.OrderRevision != sortRevision {
			return feeddata.Snapshot{}, recorderr.ErrConflict
		}
		at, id = &before.PublishedAt, before.ID
	}
	rows, err := tx.QueryContext(ctx, transaction.FeedPostSelect+`
		WHERE (?1 IS NULL OR (`+transaction.FeedPostOrder+`)<(?1,?2))
		AND (?4='' OR instr(lower(p.title),lower(?4))>0 OR instr(lower(p.body),lower(?4))>0
			OR instr(lower(COALESCE(p.category,'')),lower(?4))>0)
		ORDER BY COALESCE(p.sort_at,p.published_at) DESC,COALESCE(p.sort_post_id,p.post_id) DESC LIMIT ?3`, common.TimeBind(at), id, limit+1, query)
	if err != nil {
		return feeddata.Snapshot{}, common.ReadError(ctx, "feed.posts", err)
	}
	var cursor feeddata.Cursor
	for rows.Next() {
		var position feeddata.Cursor
		post, err := transaction.ReadFeedPagePost(rows, &position)
		if err != nil {
			rows.Close()
			return feeddata.Snapshot{}, common.ReadError(ctx, "feed.scan", err)
		}
		snapshot.Posts = append(snapshot.Posts, post)
		if len(snapshot.Posts) == limit {
			cursor = position
		}
	}
	if err := rows.Err(); err != nil {
		return feeddata.Snapshot{}, common.ReadError(ctx, "feed.rows", err)
	}
	if len(snapshot.Posts) > limit {
		snapshot.Posts = snapshot.Posts[:limit]
		cursor.OrderRevision = &sortRevision
		snapshot.NextCursor = cursor.Encode()
	}
	return snapshot, common.ReadError(ctx, "feed.commit", tx.Commit())
}

const feedSnapshotRevisions = `SELECT
	COALESCE((SELECT MAX(revision) FROM feed_events),0),
	COALESCE((SELECT MAX(revision) FROM feed_events WHERE kind IN ('post_published','post_deleted','order_changed')),0),
	COALESCE((SELECT MAX(revision) FROM feed_events WHERE kind='order_changed'),0)`

func (s *FeedStore) FeedPostIconNames(ctx context.Context, ids []string) (map[string]string, error) {
	var names map[string]string
	err := s.Pool.QueryRowContext(ctx, `SELECT json_group_object(post_id, icon) FROM active_feed_posts
		WHERE post_id IN (SELECT value FROM json_each(?1))`, common.JsonArray(ids)).Scan(common.JsonInto(&names))
	return names, err
}

func (s *FeedStore) FeedPost(ctx context.Context, id string) (feeddata.Post, error) {
	return transaction.ReadFeedPost(s.Pool.QueryRowContext(ctx, transaction.FeedPostSelect+` WHERE p.post_id=?1`, id))
}

func (s *FeedStore) FeedPreferences(ctx context.Context) (feeddata.Preferences, error) {
	return readFeedPreferences(s.Pool.QueryRowContext(ctx, `SELECT prompt,updated_at,revision FROM feed_preferences`))
}

func readFeedPreferences(row common.Scanner) (feeddata.Preferences, error) {
	var prefs feeddata.Preferences
	err := row.Scan(&prefs.Prompt, common.TimeInto(&prefs.UpdatedAt), &prefs.Revision)
	prefs.UpdatedAt = prefs.UpdatedAt.UTC()
	return prefs, err
}

func (s *FeedStore) SetFeedPreferences(ctx context.Context, value string) (feeddata.Preferences, error) {
	return s.SetFeedBrief(ctx, value, "")
}

func (s *FeedStore) SetFeedBrief(ctx context.Context, value, locale string) (feeddata.Preferences, error) {
	return s.SetFeedBriefForOperation(ctx, value, locale, feeddata.Mutation{})
}

func (s *FeedStore) SetFeedBriefForOperation(ctx context.Context, value, locale string, mutation feeddata.Mutation) (feeddata.Preferences, error) {
	var prefs feeddata.Preferences
	prompt, err := feeddata.NormalizePrompt(value)
	if err != nil || !mutation.Valid() || len(locale) > 128 {
		return prefs, recorderr.ErrInvalid
	}
	input := struct {
		Prompt   string
		Locale   string
		Revision *int64
	}{prompt, locale, mutation.ExpectedRevision}
	err = s.Write(ctx, func(tx *common.Tx) error {
		if replayed, err := replayFeedOperation(ctx, tx, mutation.ID, "set_brief", input, &prefs); err != nil || replayed {
			return err
		}
		before, err := readFeedPreferences(tx.QueryRowContext(ctx, `SELECT prompt,updated_at,revision FROM feed_preferences`))
		if err != nil {
			return err
		}
		prefs = before
		if before.Prompt != prompt {
			if !mutation.Matches(before.Revision) {
				return recorderr.ErrConflict
			}
			revision, err := transaction.AppendFeedEvent(ctx, tx, "preferences_changed", "", "")
			if err != nil {
				return err
			}
			prefs, err = readFeedPreferences(tx.QueryRowContext(ctx, `UPDATE feed_preferences
				SET prompt=?1,updated_at=utc_now(),revision=?2,pending_revision=?2,pending_locale=NULLIF(?3,'')
				RETURNING prompt,updated_at,revision`, prompt, revision, locale))
			if err != nil {
				return err
			}
		}
		return recordFeedOperation(ctx, tx, mutation.ID, "set_brief", input, prefs)
	})
	return prefs, err
}

func (s *FeedStore) SetFeedReaction(ctx context.Context, id string, reaction *feeddata.Reaction) (feeddata.Post, error) {
	return s.MutateFeedReaction(ctx, id, reaction, feeddata.Mutation{})
}

func (s *FeedStore) MutateFeedReaction(ctx context.Context, id string, reaction *feeddata.Reaction, mutation feeddata.Mutation) (feeddata.Post, error) {
	var post feeddata.Post
	if !feeddata.ValidID(id) || !mutation.Valid() || (reaction != nil && !reaction.Valid()) {
		return post, recorderr.ErrInvalid
	}
	operation := struct {
		PostID   string
		Reaction *feeddata.Reaction
		Mutation feeddata.Mutation
	}{id, reaction, mutation}
	err := s.Write(ctx, func(tx *common.Tx) error {
		if reaction != nil {
			if err := transaction.MaterializeFeedWirePost(ctx, tx, id); err != nil {
				return err
			}
		}
		var err error
		post, err = transaction.ReadFeedPost(tx.QueryRowContext(ctx, transaction.FeedPostSelect+` WHERE p.post_id=?1`, id))
		if errors.Is(err, recorderr.ErrNotFound) && reaction == nil {
			post, err = readWirePost(tx.QueryRowContext(ctx, feedWirePostSelect+feedWirePostFrom+`
				JOIN feed_continuation_batches b USING(batch_id)
				WHERE r.post_id=?1 AND p.post_id IS NULL AND b.expires_at>utc_now()
				AND `+transaction.FeedWirePostVisible, id))
		}
		if err != nil {
			return err
		}
		if replayed, err := replayFeedOperation(ctx, tx, mutation.ID, "reaction", operation, &post); err != nil || replayed {
			return err
		}
		if !mutation.Matches(post.PostRevision) {
			return recorderr.ErrConflict
		}
		if !sameFeedReaction(post.Reaction, reaction) {
			var revision int64
			if err := tx.QueryRowContext(ctx, `INSERT INTO feed_events(kind,post_id,previous_reaction,reaction)
				VALUES('reaction_changed',?1,?2,?3) RETURNING revision`, id, post.Reaction, reaction).Scan(&revision); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `UPDATE feed_posts SET reaction=?2,reaction_at=utc_now(),revision=?3
				WHERE post_id=?1`, id, reaction, revision); err != nil {
				return err
			}
			post.Reaction, post.PostRevision = reaction, revision
		}
		return recordFeedOperation(ctx, tx, mutation.ID, "reaction", operation, post)
	})
	return post, err
}

func sameFeedReaction(left, right *feeddata.Reaction) bool {
	return left == nil && right == nil || left != nil && right != nil && *left == *right
}

func (s *FeedStore) FeedEvents(ctx context.Context, after int64) ([]feeddata.Event, error) {
	tx, err := s.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	rows, err := tx.QueryContext(ctx, `SELECT revision,kind,COALESCE(post_id,''),COALESCE(feed_work_id,''),created_at,previous_reaction,reaction,
 COALESCE((SELECT CASE WHEN trigger_kind='manual' THEN 'bureau' WHEN slot_id LIKE 'wire:%' THEN 'wire' WHEN slot_id LIKE 'pulse:%' THEN 'pulse' WHEN slot_id IS NOT NULL OR trigger_kind IN ('regenerate','brief_changed') THEN 'edition' ELSE 'pulse' END FROM feed_runs WHERE work_id=feed_work_id),''),
 CASE WHEN kind='post_published' THEN 1 ELSE 0 END
		FROM feed_events WHERE revision>?1 ORDER BY revision LIMIT 128`, after)
	if err != nil {
		return nil, err
	}
	events, err := common.CollectRows(rows, func(row common.Scanner) (feeddata.Event, error) {
		var event feeddata.Event
		err := row.Scan(&event.Revision, &event.Kind, &event.PostID, &event.RunID, common.TimeInto(&event.At), &event.PreviousReaction, &event.Reaction, &event.Lane, &event.NewCount)
		event.At = event.At.UTC()
		return event, err
	})
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, event := range events {
		if event.PostID != "" && event.Kind != "post_deleted" && event.Kind != "post_seen" {
			ids = append(ids, event.PostID)
		}
	}
	if len(ids) != 0 {
		posts, err := visibleFeedPosts(ctx, tx, ids)
		if err != nil {
			return nil, err
		}
		for i := range events {
			if post, ok := posts[events[i].PostID]; ok && events[i].Kind != "post_seen" {
				events[i].Post = &post
			}
		}
	}
	return events, tx.Commit()
}

// Reading pages and event replay both project only currently visible posts.
func visibleFeedPosts(ctx context.Context, tx *common.Tx, ids []string) (map[string]feeddata.Post, error) {
	postRows, err := tx.QueryContext(ctx, transaction.FeedPostSelect+` WHERE p.post_id IN (SELECT value FROM json_each(?1))`, common.JsonArray(ids))
	if err != nil {
		return nil, err
	}
	posts, err := common.CollectRows(postRows, func(row common.Scanner) (feeddata.Post, error) { return transaction.ReadFeedPost(row) })
	if err != nil {
		return nil, err
	}
	byID := make(map[string]feeddata.Post, len(posts))
	for _, post := range posts {
		byID[post.ID] = post
	}
	return byID, nil
}
