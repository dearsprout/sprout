package artifacts

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	"github.com/dearsprout/sprout/internal/shared/media"
)

// Always called before opening the write transaction. A decoder failure does
// not change whether the original MP4 can be published.
func (s *ArtifactsStore) videoThumbnail(ctx context.Context, content, supplied []byte) []byte {
	if len(supplied) > 0 || s.Rules.VideoCover == nil {
		return supplied
	}
	cover, err := s.Rules.VideoCover(ctx, content)
	if err != nil || len(cover) == 0 || media.ValidateThumbnail(cover) != nil {
		return nil
	}
	return cover
}

// BackfillVideoCovers walks one file at a time with no open cursor during
// decoding. Missing thumbnails are their own retry queue on the next startup.
func (s *ArtifactsStore) BackfillVideoCovers(ctx context.Context) error {
	var cursor int64
	for {
		var session, id string
		var digest []byte
		var size int
		err := s.Pool.QueryRowContext(ctx, `SELECT rowid,session_id,artifact_id,content_bytes,unhex(content_sha256)
    FROM active_artifacts WHERE rowid>?1 AND media_type='video/mp4' AND deleted_at IS NULL
    AND thumbnail IS NULL ORDER BY rowid LIMIT 1`, cursor).Scan(&cursor, &session, &id, &size, &digest)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		content, err := s.ReadFile("video/mp4", digest, size)
		if err != nil {
			continue
		}
		cover := s.videoThumbnail(ctx, content, nil)
		if len(cover) == 0 {
			continue
		}
		if err := s.Write(ctx, func(tx *common.Tx) error {
			result, err := tx.ExecContext(ctx, `UPDATE artifacts SET thumbnail=?1,modified_at=?2
    WHERE session_id=?3 AND artifact_id=?4 AND content_sha256=?5 AND media_type='video/mp4'
    AND deleted_at IS NULL AND thumbnail IS NULL`, cover, common.TimeBind(time.Now().UTC()), session, id, common.SHA256Bind(digest))
			if err != nil {
				return err
			}
			if n, err := result.RowsAffected(); err != nil || n == 0 {
				return err
			}
			return transaction.PublishArtifact(ctx, tx, session, "", id, "updated")
		}); err != nil {
			return err
		}
	}
}

func (s *ArtifactsStore) VideoThumbnailAt(ctx context.Context, session, id string, seconds float64) ([]byte, error) {
	if s.Rules.VideoFrame == nil {
		return nil, nil
	}
	content, err := s.VideoContent(ctx, session, id)
	if err != nil {
		return nil, err
	}
	return s.Rules.VideoFrame(ctx, content, seconds)
}
