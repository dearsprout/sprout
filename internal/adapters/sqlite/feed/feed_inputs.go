package feed

import (
	"context"
	"net/url"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	feeddata "github.com/dearsprout/sprout/internal/features/feed/contract"
)

// Keep deleted discussions out of both editorial feedback and read streaks.
const feedObservations = `WITH discussion_events AS (
		SELECT e.post_id,e.created_at,(e.discussion_message_id IS NULL OR EXISTS(
			SELECT 1 FROM active_messages m JOIN chat_events h USING(event_seq)
			JOIN active_session_events se USING(event_seq)
			WHERE m.message_id=e.discussion_message_id AND m.role='user' AND h.visibility='visible'
			AND se.session_id=e.discussion_session_id)) AS active
		FROM feed_events e WHERE e.kind='discussion_recorded'
	), discussions AS (
		SELECT post_id,count(*) AS recorded,max(active) AS active,max(CASE WHEN active THEN created_at END) AS discussed_at
		FROM discussion_events GROUP BY post_id
	), shared AS (
		SELECT post_id,max(created_at) AS shared_at FROM feed_events WHERE kind='share_recorded' GROUP BY post_id
	), observed AS (
		SELECT p.post_id,p.feed_work_id,p.edition_work_id,p.title,p.category,p.reaction,p.published_at,
		((discussion.recorded IS NULL AND p.discussion_count>0) OR COALESCE(discussion.active,0)) AS active,
		shared.post_id IS NOT NULL AS shared,
		(SELECT max(value) FROM json_each(json_array(CASE WHEN p.reaction IS NOT NULL THEN p.reaction_at END,
		 shared.shared_at,discussion.discussed_at))) AS observed_at
		FROM active_feed_posts p LEFT JOIN discussions discussion USING(post_id) LEFT JOIN shared USING(post_id)
		WHERE p.origin='generated'
	)`

func SnapshotFeedInputs(ctx context.Context, tx *common.Tx, trigger string) ([]feeddata.Coverage, []feeddata.Feedback, int64, error) {
	coverage := []feeddata.Coverage{}
	feedback := []feeddata.Feedback{}
	if trigger == feeddata.TriggerManual {
		return coverage, feedback, 0, nil
	}
	// Match the published title within its run: a rejected draft can shift
	// positions. Include the entire last day even when it exceeds 32 posts.
	rows, err := tx.QueryContext(ctx, `SELECT EXISTS(SELECT 1 FROM feed_post_reads r WHERE r.post_id=p.post_id),p.title,COALESCE(p.category,''),COALESCE(p.source_url,''),p.published_at,p.body,COALESCE(p.editorial_json->'$.sources','[]'),
		`+transaction.FeedPostTopic+`
		FROM active_feed_posts p WHERE p.origin='generated' ORDER BY p.published_at DESC,p.post_id DESC
		LIMIT max(32,(SELECT count(*) FROM active_feed_posts WHERE origin='generated'
			AND published_at >= (strftime('%Y-%m-%d %H:%M:%f',utc_now(),'-24 hours') || '000000+00:00')))`)
	if err != nil {
		return nil, nil, 0, err
	}
	coverage, err = common.CollectRows(rows, func(row common.Scanner) (feeddata.Coverage, error) {
		var item feeddata.Coverage
		err := row.Scan(&item.Seen, &item.Title, &item.Category, &item.SourceURL, common.TimeInto(&item.PublishedAt), &item.Body, common.JsonInto(&item.Sources), &item.Topic)
		if parsed, parseErr := url.Parse(item.SourceURL); parseErr == nil {
			parsed.RawQuery, parsed.Fragment, parsed.ForceQuery = "", "", false
			item.SourceURL = parsed.String()
		}
		item.PublishedAt = item.PublishedAt.UTC()
		return item, err
	})
	if err != nil {
		return nil, nil, 0, err
	}
	rows, err = tx.QueryContext(ctx, feedObservations+`
	SELECT title,COALESCE(category,''),reaction,active,shared,observed_at FROM observed
	WHERE reaction IS NOT NULL OR active OR shared
	ORDER BY COALESCE(observed_at,published_at) DESC,post_id DESC LIMIT 48`)
	if err != nil {
		return nil, nil, 0, err
	}
	feedback, err = common.CollectRows(rows, func(row common.Scanner) (feeddata.Feedback, error) {
		var item feeddata.Feedback
		var observed common.Time
		err := row.Scan(&item.Title, &item.Category, &item.Reaction, &item.Discussion, &item.Shared, &observed)
		if observed.Valid {
			value := observed.Time
			item.ObservedAt = &value
		}
		item.Taste = item.ObservedTaste()
		return item, err
	})
	if err != nil {
		return nil, nil, 0, err
	}
	var revision int64
	err = tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(revision),0) FROM feed_events
		WHERE kind IN ('reaction_changed','discussion_recorded','discussion_withdrawn','share_recorded','post_deleted','post_changed')`).Scan(&revision)
	return coverage, feedback, revision, err
}
