package artifacts

import (
	"context"
	"errors"
	"fmt"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	artifactsdata "github.com/dearsprout/sprout/internal/features/artifacts/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/shared/media"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	"io"
	"strings"
	"time"
)

func (s *ArtifactsStore) Artifacts(ctx context.Context, sessionID string) ([]artifactsdata.Artifact, error) {
	rows, err := s.Pool.QueryContext(ctx, `SELECT `+transaction.ArtifactColumns+`
		FROM active_artifacts a JOIN active_sessions s USING(session_id)
		WHERE a.session_id=?1 AND a.deleted_at IS NULL AND s.archived_at IS NULL
		ORDER BY a.modified_at DESC NULLS LAST,a.artifact_id`, sessionID)
	if err != nil {
		return nil, err
	}
	return common.CollectRows(rows, func(row common.Scanner) (artifactsdata.Artifact, error) { return transaction.ScanArtifact(row) })
}

func (s *ArtifactsStore) Artifact(ctx context.Context, sessionID, id string) (artifactsdata.Artifact, error) {
	return transaction.ScanArtifact(s.Pool.QueryRowContext(ctx, `SELECT `+transaction.ArtifactColumns+`
		FROM active_artifacts a JOIN active_sessions s USING(session_id)
		WHERE a.session_id=?1 AND a.artifact_id=?2 AND s.archived_at IS NULL`, sessionID, id))
}

func (s *ArtifactsStore) ArtifactIDByPath(ctx context.Context, sessionID, path string) (string, error) {
	var id string
	err := s.Pool.QueryRowContext(ctx, `SELECT a.artifact_id FROM active_artifacts a JOIN active_sessions s USING(session_id)
 WHERE a.session_id=?1 AND a.path=?2 AND a.deleted_at IS NULL AND s.archived_at IS NULL`, sessionID, path).Scan(&id)
	return id, transaction.Missing(err)
}

func (s *ArtifactsStore) ArtifactContent(ctx context.Context, sessionID, id string, thumbnail bool) (artifactsdata.Artifact, []byte, error) {
	var body []byte
	var digest []byte
	var present bool
	item, err := transaction.ScanArtifact(s.Pool.QueryRowContext(ctx, `SELECT `+transaction.ArtifactColumns+`,unhex(a.content_sha256),
 CASE WHEN ?3 THEN a.thumbnail ELSE CAST(r.data_json->>'body' AS BLOB) END,
 CASE WHEN ?3 THEN a.thumbnail IS NOT NULL ELSE r.data_json->>'body' IS NOT NULL END
 FROM active_artifacts a JOIN active_sessions s USING(session_id)
 LEFT JOIN active_session_resources r ON r.session_id=a.session_id AND r.kind='file' AND r.resource_id=a.path AND a.content_sha256 IS NULL AND a.deleted_at IS NULL
 WHERE a.session_id=?1 AND a.artifact_id=?2 AND s.archived_at IS NULL`, sessionID, id, thumbnail), &digest, &body, &present)
	if err != nil || item.Status == artifactsdata.ArtifactDeleted {
		return item, nil, err
	}
	if !thumbnail && digest != nil && !strings.HasPrefix(item.MediaType, "audio/") && item.MediaType != "video/mp4" {
		body, err = s.ReadFile(item.MediaType, digest, item.Size)
		return item, body, err
	}
	if !present {
		return item, nil, recorderr.ErrNotFound
	}
	if body == nil {
		body = []byte{}
	}
	return item, body, nil
}

func (s *ArtifactsStore) ReadFile(kind string, digest []byte, size int) ([]byte, error) {
	if s.Files == nil {
		return nil, artifactsdata.ErrFileMissing
	}
	file, err := s.Files.Open(kind, digest, size)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	body := make([]byte, size)
	if _, err = io.ReadFull(file, body); err != nil {
		return nil, artifactsdata.ErrFileMissing
	}
	return body, nil
}

func (s *ArtifactsStore) ArtifactWriteResult(ctx context.Context, work workdata.Work, key, signature string) (artifactsdata.Artifact, error) {
	return artifactWriteResult(ctx, s.Pool, work, key, signature)
}

func artifactWriteResult(ctx context.Context, db transaction.RowQueryer, work workdata.Work, key, signature string) (artifactsdata.Artifact, error) {
	var previous string
	err := db.QueryRowContext(ctx, `SELECT request_sha256 FROM artifact_writes
		WHERE session_id=?1 AND work_id=?2 AND effect_id=?3`, work.SessionID, work.ID, key).Scan(&previous)
	if err != nil {
		return artifactsdata.Artifact{}, transaction.Missing(err)
	}
	if previous != signature {
		return artifactsdata.Artifact{}, recorderr.ErrConflict
	}
	return transaction.ScanArtifact(db.QueryRowContext(ctx, `SELECT `+transaction.ArtifactColumns+`
		FROM artifact_writes w JOIN active_artifacts a USING(session_id,artifact_id)
		WHERE w.effect_id=?1 AND w.session_id=?2 AND w.work_id=?3`, key, work.SessionID, work.ID))
}

func (s *ArtifactsStore) PresentArtifact(ctx context.Context, work workdata.Work, id string) (artifactsdata.Artifact, error) {
	var item artifactsdata.Artifact
	err := s.Write(ctx, func(tx *common.Tx) error {
		if _, err := transaction.AssertLease(ctx, tx, work); err != nil {
			return err
		}
		if !work.InteractiveChat() {
			return recorderr.ErrNotFound
		}
		var err error
		item, err = transaction.ScanArtifact(tx.QueryRowContext(ctx, `SELECT `+transaction.ArtifactColumns+`
			FROM active_artifacts a JOIN active_sessions s USING(session_id)
			JOIN active_work_items w USING(session_id)
			WHERE w.work_id=?1 AND a.session_id=?2 AND a.artifact_id=?3 AND s.archived_at IS NULL AND a.deleted_at IS NULL
			AND NOT EXISTS (SELECT 1 FROM active_avatar_candidates c WHERE c.session_id=a.session_id AND c.artifact_id=a.artifact_id)`, work.ID, work.SessionID, id))
		if err != nil {
			return err
		}
		return transaction.AppendArtifactMessage(ctx, tx, work, item)
	})
	return item, err
}

func (s *ArtifactsStore) ArtifactReceipt(ctx context.Context, work workdata.Work, key, id string) (artifactsdata.Artifact, error) {
	if id != "" {
		return transaction.ScanArtifact(s.Pool.QueryRowContext(ctx, `SELECT `+transaction.ArtifactColumns+`
			FROM active_artifacts a JOIN active_message_artifacts ma USING(session_id,artifact_id)
			JOIN active_messages m USING(event_seq)
			WHERE a.session_id=? AND a.artifact_id=? AND m.message_id=?`, work.SessionID, id, transaction.ArtifactMessageID(work.ID, id)))
	}
	return transaction.ScanArtifact(s.Pool.QueryRowContext(ctx, `SELECT `+transaction.ArtifactColumns+`
		FROM artifact_writes w JOIN active_artifacts a USING(session_id,artifact_id)
		WHERE w.session_id=? AND w.work_id=? AND w.effect_id=?`, work.SessionID, work.ID, key))
}

func (s *ArtifactsStore) WriteArtifact(ctx context.Context, work workdata.Work, in artifactsdata.ArtifactWrite) (artifactsdata.Artifact, error) {
	var item artifactsdata.Artifact
	var info media.VideoInfo
	if in.MediaType == artifactsdata.VideoMediaType {
		if (!in.File && !validVideoPath(in.Path)) || in.Replace != "" {
			return item, fmt.Errorf("%w: use a relative .mp4 workspace path", recorderr.ErrInvalid)
		}
		var err error
		info, in.Thumbnail, err = validateVideoContent(in.Content, in.Thumbnail)
		if err != nil {
			return item, err
		}
		in.Thumbnail = s.videoThumbnail(ctx, in.Content, in.Thumbnail)
	} else if strings.HasPrefix(in.MediaType, "audio/") {
		kind, duration := media.InspectAudio(in.Content)
		if kind != in.MediaType || in.Thumbnail != nil || in.Replace != "" {
			return item, recorderr.ErrInvalid
		}
		info.DurationMS = duration
	}
	err := s.Write(ctx, func(tx *common.Tx) error {
		if err := writeArtifact(ctx, tx, work, in, info, &item); err != nil {
			return err
		}
		if in.PresentNow && work.InteractiveChat() && item.Status == artifactsdata.ArtifactReady {
			return transaction.AppendArtifactMessage(ctx, tx, work, item)
		}
		return nil
	})
	return item, err
}

func writeArtifact(ctx context.Context, tx *common.Tx, work workdata.Work, in artifactsdata.ArtifactWrite, info media.VideoInfo, result *artifactsdata.Artifact) error {
	var item artifactsdata.Artifact
	if _, err := transaction.AssertLease(ctx, tx, work); err != nil {
		return err
	}
	var owned bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(
			SELECT 1 FROM active_work_items w JOIN active_sessions s USING(session_id)
			WHERE w.work_id=?1 AND w.session_id=?2 AND s.archived_at IS NULL
		)`, work.ID, work.SessionID).Scan(&owned); err != nil {
		return err
	}
	if !owned {
		return recorderr.ErrNotFound
	}
	previous, err := artifactWriteResult(ctx, tx, work, in.Key, in.Signature)
	if err == nil {
		*result = previous
		return nil
	}
	if !errors.Is(err, recorderr.ErrNotFound) {
		return err
	}

	var immutable bool
	item, err = transaction.ScanArtifact(tx.QueryRowContext(ctx, `SELECT `+transaction.ArtifactColumns+`,a.content_sha256 IS NOT NULL
			FROM active_artifacts a WHERE a.session_id=?1 AND a.path=?2 AND a.deleted_at IS NULL`,
		work.SessionID, in.Path), &immutable)
	if err != nil && !errors.Is(err, recorderr.ErrNotFound) {
		return err
	}
	exists := err == nil
	// Only workspace text may be revised in place. Published media
	// content and stored thumbnails have an immutable artifact ID.
	isText := !in.File && strings.HasPrefix(in.MediaType, "text/")
	// Check creation in the write transaction so a concurrent delete cannot
	// turn a second-level delegate's revision into a new artifact.
	if isText && work.Kind == workdata.KindSubagent && work.DelegationDepth >= 2 && (!exists || in.Exclusive) {
		return recorderr.ErrNotFound
	}
	if exists && (immutable || in.Exclusive || !isText || item.MediaType != in.MediaType) {
		return recorderr.ErrConflict
	}
	body := in.Content
	if in.Replace != "" {
		if !exists || !isText {
			return recorderr.ErrNotFound
		}
		var original string
		if err := tx.QueryRowContext(ctx, `SELECT data_json->>'body' FROM active_session_resources
				WHERE session_id=?1 AND kind='file' AND resource_id=?2`, work.SessionID, in.Path).Scan(&original); err != nil {
			return transaction.Missing(err)
		}
		if strings.Count(original, in.Replace) != 1 {
			return fmt.Errorf("%w: old text must match exactly once", recorderr.ErrInvalid)
		}
		body = []byte(strings.Replace(original, in.Replace, string(body), 1))
	}
	if isText && (len(body) > artifactsdata.MaxWorkspaceTextBytes || strings.ContainsRune(string(body), 0)) {
		return fmt.Errorf("%w: invalid or oversized workspace text", recorderr.ErrInvalid)
	}

	now := time.Now().UTC().Truncate(time.Microsecond)
	if exists && !now.After(item.ModifiedAt) {
		now = item.ModifiedAt.Add(time.Microsecond)
	}
	id, op := item.ID, "updated"
	if !exists {
		id, op = recorderr.NewID(), "created"
	}
	var digest []byte
	if !isText {
		digest, err = tx.StoreFile(in.MediaType, body)
		if err != nil {
			return err
		}
	} else {
		if err := transaction.WriteWorkspaceText(ctx, tx, work.SessionID, in.Path, string(body), now); err != nil {
			return err
		}
	}
	item, err = transaction.ScanArtifact(tx.QueryRowContext(ctx, `INSERT INTO artifacts AS a
			(session_id,artifact_id,path,media_type,content_bytes,modified_at,thumbnail,content_sha256,duration_ms,width,height)
			VALUES(?1,?2,?3,?4,?5,?6,?7,?8,?9,?10,?11)
			ON CONFLICT (session_id,artifact_id) DO UPDATE SET content_bytes=excluded.content_bytes,
				modified_at=excluded.modified_at,thumbnail=excluded.thumbnail
			RETURNING `+transaction.ArtifactReturningColumns,
		work.SessionID, id, in.Path, in.MediaType, len(body), common.TimeBind(now), in.Thumbnail, common.SHA256Bind(digest),
		info.DurationMS, info.Width, info.Height))
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO artifact_writes(effect_id,request_sha256,session_id,work_id,artifact_id)
			VALUES(?1,?2,?3,?4,?5)`, in.Key, in.Signature, work.SessionID, work.ID, item.ID); err != nil {
		return err
	}
	*result = item
	return transaction.PublishArtifact(ctx, tx, work.SessionID, work.ID, item.ID, op)
}

func (s *ArtifactsStore) DeleteArtifact(ctx context.Context, sessionID, id string) error {
	return s.Write(ctx, func(tx *common.Tx) error {
		item, err := transaction.ScanArtifact(tx.QueryRowContext(ctx, `SELECT `+transaction.ArtifactColumns+`
			FROM active_artifacts a JOIN active_sessions s USING(session_id)
			WHERE a.session_id=?1 AND a.artifact_id=?2 AND s.archived_at IS NULL`, sessionID, id))
		if err != nil || item.Status == artifactsdata.ArtifactDeleted {
			return err
		}
		if err := tx.ReleaseFiles(ctx, sessionID, id); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE artifacts SET deleted_at=utc_now(),thumbnail=NULL
			WHERE session_id=?1 AND artifact_id=?2`, sessionID, id); err != nil {
			return err
		}
		if strings.HasPrefix(item.MediaType, "text/") {
			if _, err := tx.ExecContext(ctx, `DELETE FROM session_resources WHERE session_id=?1 AND kind='file' AND resource_id=?2`, sessionID, item.Path); err != nil {
				return err
			}
		}
		return transaction.PublishArtifact(ctx, tx, sessionID, "", id, "deleted")
	})
}
