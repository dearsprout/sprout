package feed

import (
	"context"
	"net/url"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	feeddata "github.com/dearsprout/sprout/internal/features/feed/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
)

func feedWirePlan(ctx context.Context, tx *common.Tx, locale string, candidates []string) (feeddata.WirePlan, int64, error) {
	var plan feeddata.WirePlan
	var revision int64
	request := workdata.ModelRequest{Candidates: candidates}
	var err error
	plan.Model, err = request.Resolve()
	if err != nil {
		return plan, revision, err
	}
	plan.Feed.Instruction = feeddata.ScheduledBrief
	plan.Feed.Locale = locale
	plan.Feed.Edition, err = readFeedEdition(ctx, tx)
	if err != nil {
		return plan, revision, err
	}
	if err := tx.QueryRowContext(ctx, `SELECT p.prompt,p.revision,s.policy='system'
		FROM feed_preferences p JOIN feed_schedule s USING(singleton)
		WHERE p.singleton`).Scan(&plan.Feed.Prompt, &revision, &plan.UseCachedTopics); err != nil {
		return plan, revision, err
	}
	plan.Feed.PromptRevision = revision
	plan.Feed.Coverage, plan.Feed.Feedback, plan.Feed.FeedbackRevision, err = SnapshotFeedInputs(ctx, tx, feeddata.TriggerVisit)
	if err != nil {
		return plan, revision, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT r.title,COALESCE(r.category,''),COALESCE(r.source_url,''),r.published_at
		FROM feed_continuation_receipts r JOIN feed_continuation_batches b USING(batch_id)
		WHERE r.deleted_at IS NULL AND b.prompt_revision=?1 AND b.expires_at>utc_now()
		AND NOT EXISTS(SELECT 1 FROM active_feed_posts p WHERE p.post_id=r.post_id)
		ORDER BY r.published_at DESC,r.post_id DESC LIMIT 24`, revision)
	if err != nil {
		return plan, revision, err
	}
	prior, err := common.CollectRows(rows, func(row common.Scanner) (feeddata.Coverage, error) {
		var item feeddata.Coverage
		err := row.Scan(&item.Title, &item.Category, &item.SourceURL, common.TimeInto(&item.PublishedAt))
		if parsed, parseErr := url.Parse(item.SourceURL); parseErr == nil {
			parsed.RawQuery, parsed.Fragment, parsed.ForceQuery = "", "", false
			item.SourceURL = parsed.String()
		}
		item.PublishedAt = item.PublishedAt.UTC()
		return item, err
	})
	plan.Feed.Coverage = append(prior, plan.Feed.Coverage...)
	return plan, revision, err
}

const feedWirePostSelect = `SELECT r.post_id,COALESCE(p.icon,r.icon),COALESCE(p.title,r.title),COALESCE(p.body,r.body),COALESCE(p.why,r.why),
	COALESCE(p.category,r.category,''),COALESCE(p.source_url,r.source_url,''),
	r.published_at,p.post_id IS NULL,p.reaction,COALESCE(p.discussion_count,0),COALESCE(p.revision,0),seen.seen_at,COALESCE(p.editorial_json,r.editorial_json)`

const feedWirePostFrom = ` FROM feed_continuation_receipts r LEFT JOIN active_feed_posts p ON p.post_id=r.post_id
	LEFT JOIN feed_post_reads seen ON seen.post_id=r.post_id`

func readWirePost(row common.Scanner) (feeddata.Post, error) {
	return readWirePostWith(row)
}

func readWirePostWith(row common.Scanner, extra ...any) (feeddata.Post, error) {
	post := feeddata.Post{Origin: feeddata.OriginGenerated}
	err := row.Scan(append([]any{&post.ID, &post.Icon, &post.Title, &post.Body, &post.Why, &post.Category, &post.SourceURL,
		common.TimeInto(&post.PublishedAt), &post.Temporary, &post.Reaction, &post.Discussions, &post.PostRevision, common.NullableTimeInto(&post.SeenAt), common.JsonInto(&post.Editorial)}, extra...)...)
	post.PublishedAt = post.PublishedAt.UTC()
	if post.CoverID != "" {
		post.ImageURL = "/api/v1/feed/posts/" + url.PathEscape(post.ID) + "/image"
	}
	return post, transaction.Missing(err)
}

func (s *FeedStore) FeedWirePost(ctx context.Context, id string) (feeddata.Post, error) {
	return readWirePost(s.Pool.QueryRowContext(ctx, feedWirePostSelect+feedWirePostFrom+`
		JOIN feed_continuation_batches b USING(batch_id)
		WHERE r.post_id=?1 AND p.post_id IS NULL AND b.expires_at>utc_now() AND `+transaction.FeedWirePostVisible, id))
}

func (s *FeedStore) ShareFeedPost(ctx context.Context, id string) (feeddata.Post, error) {
	var post feeddata.Post
	err := s.Write(ctx, func(tx *common.Tx) error {
		if err := transaction.MaterializeFeedWirePost(ctx, tx, id); err != nil {
			return err
		}
		var err error
		post, err = transaction.ReadFeedPost(tx.QueryRowContext(ctx, transaction.FeedPostSelect+` WHERE p.post_id=?1`, id))
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO feed_events(kind,post_id) VALUES('share_recorded',?1)
			ON CONFLICT (post_id) WHERE kind='share_recorded' DO NOTHING`, id)
		return err
	})
	return post, err
}
