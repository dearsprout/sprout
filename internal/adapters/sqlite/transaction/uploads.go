package transaction

import (
	"context"
	"errors"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	artifactsdata "github.com/dearsprout/sprout/internal/features/artifacts/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	"path"
	"strings"
	"time"
)

const UploadColumns = `upload_id,kind,name,media_type,content_bytes,duration_ms,width,height,has_thumbnail,expires_at`

type UploadDraft struct {
	artifactsdata.Upload
	Content, Thumbnail []byte
}

func ScanUpload(row common.Scanner, extra ...any) (artifactsdata.Upload, error) {
	var item artifactsdata.Upload
	err := row.Scan(append([]any{&item.ID, &item.Kind, &item.Name, &item.MediaType, &item.Size,
		&item.DurationMS, &item.Width, &item.Height, &item.HasThumbnail, common.TimeInto(&item.ExpiresAt)}, extra...)...)
	return item, Missing(err)
}

func promoteUploads(ctx context.Context, tx *common.Tx, sessionID, workID string, ids []string) ([]artifactsdata.Artifact, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	now := time.Now().UTC().Truncate(time.Microsecond)
	drafts := make([]artifactsdata.Upload, 0, len(ids))
	var missingIDs []string
	var alreadyUsed bool
	for _, id := range ids {
		var used bool
		draft, err := ScanUpload(tx.QueryRowContext(ctx, `SELECT `+UploadColumns+`,is_consumed
			FROM uploads WHERE upload_id=?1 AND (is_consumed=1 OR expires_at>?2)`, id, common.TimeBind(now)), &used)
		if errors.Is(err, recorderr.ErrNotFound) {
			missingIDs = append(missingIDs, id)
			continue
		}
		if err != nil {
			return nil, err
		}
		alreadyUsed = alreadyUsed || used
		drafts = append(drafts, draft)
	}
	if len(missingIDs) != 0 {
		return nil, &artifactsdata.MissingUploads{IDs: missingIDs}
	}
	if alreadyUsed {
		return nil, recorderr.ErrConflict
	}
	items := make([]artifactsdata.Artifact, 0, len(drafts))
	for _, draft := range drafts {
		id := strings.TrimPrefix(draft.ID, "upl_")
		filename := path.Join("imports", id, draft.Name)
		var digest []byte
		if draft.Kind != "file" {
			var body []byte
			if err := tx.QueryRowContext(ctx, "SELECT content FROM uploads WHERE upload_id=?", draft.ID).Scan(&body); err != nil {
				return nil, err
			}
			var err error
			digest, err = tx.StoreFile(draft.MediaType, body)
			if err != nil {
				return nil, err
			}
		} else {
			var body string
			if err := tx.QueryRowContext(ctx, `SELECT CAST(content AS TEXT) FROM uploads WHERE upload_id=?1`, draft.ID).Scan(&body); err != nil {
				return nil, err
			}
			if err := WriteWorkspaceText(ctx, tx, sessionID, filename, body, now); err != nil {
				return nil, err
			}
		}
		item, err := ScanArtifact(tx.QueryRowContext(ctx, `INSERT INTO artifacts
			(session_id,artifact_id,path,media_type,content_bytes,modified_at,thumbnail,content_sha256,duration_ms,width,height)
			SELECT ?1,?2,?3,media_type,content_bytes,?4,thumbnail,?6,
				duration_ms,CASE WHEN kind='video' THEN width ELSE 0 END,CASE WHEN kind='video' THEN height ELSE 0 END
			FROM uploads WHERE upload_id=?5 RETURNING `+ArtifactReturningColumns,
			sessionID, id, filename, common.TimeBind(now), draft.ID, common.SHA256Bind(digest)))
		if err != nil {
			return nil, err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE uploads SET is_consumed=1,content=NULL,thumbnail=NULL WHERE upload_id=?1`, draft.ID); err != nil {
			return nil, err
		}
		if err := PublishArtifact(ctx, tx, sessionID, workID, item.ID, "created"); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, nil
}
