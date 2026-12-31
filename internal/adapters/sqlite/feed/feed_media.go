package feed

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	publicwebcontract "github.com/dearsprout/sprout/internal/shared/publicweb"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func (s *FeedStore) SaveFeedImage(ctx context.Context, work workdata.Work, image publicwebcontract.Image) (string, error) {
	if !work.KindPolicy().FeedProduction || len(image.Data) == 0 ||
		len(image.Data) > publicwebcontract.MaxImageBytes || image.MediaType != "image/png" && image.MediaType != "image/jpeg" {
		return "", recorderr.ErrInvalid
	}
	digest := sha256.Sum256(image.Data)
	id := hex.EncodeToString(digest[:])
	err := s.Write(ctx, func(tx *common.Tx) error {
		if _, err := transaction.AssertLease(ctx, tx, work); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO feed_images(image_id,media_type,content) VALUES(?1,?2,?3)
			ON CONFLICT(image_id) DO NOTHING`, id, image.MediaType, image.Data)
		return err
	})
	return id, err
}

func (s *FeedStore) FeedImage(ctx context.Context, id string, index int) (publicwebcontract.Image, error) {
	var picture publicwebcontract.Image
	err := s.Pool.QueryRowContext(ctx, `SELECT i.media_type,i.content FROM feed_images i JOIN (
		SELECT editorial_json AS cover FROM active_feed_posts WHERE post_id=?1
		UNION ALL
		SELECT r.editorial_json FROM feed_continuation_receipts r JOIN feed_continuation_batches b USING(batch_id)
		WHERE r.post_id=?1 AND b.expires_at>utc_now() AND `+transaction.FeedWirePostVisible+`
			AND NOT EXISTS (SELECT 1 FROM active_feed_posts p WHERE p.post_id=r.post_id)
	) visible ON i.image_id=CASE ?2 WHEN 0 THEN visible.cover->>'coverId' WHEN 1 THEN json_extract(visible.cover,'$.extraImageIds[0]') WHEN 2 THEN json_extract(visible.cover,'$.extraImageIds[1]') END`, id, index).Scan(&picture.MediaType, &picture.Data)
	return picture, transaction.Missing(err)
}
