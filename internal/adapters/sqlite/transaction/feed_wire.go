package transaction

import (
	"context"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
)

const FeedWirePostVisible = `r.deleted_at IS NULL`

func MaterializeFeedWirePost(ctx context.Context, tx *common.Tx, id string) error {
	inserted, err := tx.ExecContext(ctx, `INSERT INTO feed_posts (post_id,origin,title,body,why,category,source_url,published_at,editorial_json,icon,deleted_at)
		SELECT r.post_id,'generated',r.title,r.body,r.why,r.category,r.source_url,r.published_at,r.editorial_json,r.icon,r.deleted_at
		FROM feed_continuation_receipts r JOIN feed_continuation_batches b USING(batch_id)
		WHERE r.post_id=?1 AND b.expires_at>utc_now() ON CONFLICT (post_id) DO NOTHING`, id)
	if err != nil || common.Affected(inserted) == 0 {
		return err
	}
	visible, err := common.ScanScalar[bool](tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM active_feed_posts WHERE post_id=?)", id))
	if err != nil || !visible {
		return err
	}
	_, err = AppendFeedEvent(ctx, tx, "post_published", id, "")
	return err
}
