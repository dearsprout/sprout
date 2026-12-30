package artifacts

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	artifactsdata "github.com/dearsprout/sprout/internal/features/artifacts/contract"
	"github.com/dearsprout/sprout/internal/shared/media"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	"io"
	"io/fs"
	"path"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

func (s *ArtifactsStore) ImportVideo(ctx context.Context, sessionID string, input artifactsdata.VideoImport) (artifactsdata.VideoImportResult, bool, error) {
	input.RequestID = strings.TrimSpace(input.RequestID)
	input.Name = strings.TrimSpace(input.Name)
	input.Caption = strings.TrimSpace(input.Caption)
	if input.RequestID == "" || !utf8.ValidString(input.RequestID) ||
		utf8.RuneCountInString(input.RequestID) > 128 || strings.ContainsFunc(input.RequestID, unicode.IsControl) {
		return artifactsdata.VideoImportResult{}, false, fmt.Errorf("%w: invalid video request ID", recorderr.ErrInvalid)
	}
	if len(input.Name) > 240 || path.Base(input.Name) != input.Name || !validVideoPath(input.Name) {
		return artifactsdata.VideoImportResult{}, false, fmt.Errorf("%w: use an .mp4 filename", recorderr.ErrInvalid)
	}
	if !utf8.ValidString(input.Caption) || len(input.Caption) > 64<<10 || strings.ContainsRune(input.Caption, 0) {
		return artifactsdata.VideoImportResult{}, false, fmt.Errorf("%w: invalid video caption", recorderr.ErrInvalid)
	}

	info, thumbnail, err := validateVideoContent(input.Content, input.Thumbnail)
	if err != nil {
		return artifactsdata.VideoImportResult{}, false, err
	}
	hash := sha256.New()
	fmt.Fprintf(hash, "%s\x00%s\x00%t\x00", input.Name, input.Caption, input.AttachToChat)
	digest := sha256.Sum256(input.Content)
	hash.Write(digest[:])
	coverDigest := sha256.Sum256(thumbnail)
	hash.Write(coverDigest[:])
	signature := hash.Sum(nil)
	// A generated cover is derived data. Only caller-supplied bytes participate in idempotency.
	thumbnail = s.videoThumbnail(ctx, input.Content, thumbnail)

	var result artifactsdata.VideoImportResult
	var created bool
	err = s.Write(ctx, func(tx *common.Tx) error {
		var openSession string
		if err := tx.QueryRowContext(ctx, `SELECT session_id FROM active_sessions
			WHERE session_id=?1 AND archived_at IS NULL`, sessionID).Scan(&openSession); err != nil {
			return transaction.Missing(err)
		}
		var previous []byte
		item, err := transaction.ScanArtifact(tx.QueryRowContext(ctx, `SELECT `+transaction.ArtifactColumns+`,unhex(i.request_sha256),COALESCE(i.message_id,'')
			FROM video_imports i JOIN active_artifacts a USING(session_id,artifact_id)
			WHERE i.session_id=?1 AND i.request_id=?2`, sessionID, input.RequestID), &previous, &result.MessageID)
		if err == nil {
			if !bytes.Equal(previous, signature) {
				return recorderr.ErrConflict
			}
			result.Artifact = item
			return nil
		}
		if !errors.Is(err, recorderr.ErrNotFound) {
			return err
		}

		now := time.Now().UTC().Truncate(time.Microsecond)
		id := recorderr.NewID()
		filename := path.Join("imports", id, input.Name)
		sum, err := tx.StoreFile("video/mp4", input.Content)
		if err != nil {
			return err
		}
		item, err = transaction.ScanArtifact(tx.QueryRowContext(ctx, `INSERT INTO artifacts AS a
			(session_id,artifact_id,path,media_type,content_bytes,modified_at,thumbnail,content_sha256,duration_ms,width,height)
			VALUES(?1,?2,?3,'video/mp4',?4,?5,?6,?7,?8,?9,?10) RETURNING `+transaction.ArtifactReturningColumns,
			sessionID, id, filename, len(input.Content), common.TimeBind(now), thumbnail, common.SHA256Bind(sum),
			info.DurationMS, info.Width, info.Height))
		if err != nil {
			return err
		}
		if err := transaction.PublishArtifact(ctx, tx, sessionID, "", item.ID, "created"); err != nil {
			return err
		}
		if input.AttachToChat {
			result.MessageID, err = appendImportedArtifact(ctx, tx, sessionID, input.Caption, item, now)
			if err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO video_imports
			(session_id,request_id,request_sha256,artifact_id,message_id)
			VALUES(?1,?2,?3,?4,NULLIF(?5,''))`, sessionID, input.RequestID, common.SHA256Bind(signature), item.ID, result.MessageID); err != nil {
			return err
		}
		result.Artifact = item
		created = true
		return nil
	})
	if err != nil {
		return artifactsdata.VideoImportResult{}, false, err
	}
	return result, created, nil
}

func appendImportedArtifact(ctx context.Context, tx *common.Tx, sessionID, caption string, artifact artifactsdata.Artifact, now time.Time) (string, error) {
	data, err := json.Marshal(struct {
		Attachments []artifactsdata.Artifact `json:"attachments"`
	}{Attachments: []artifactsdata.Artifact{artifact}})
	if err != nil {
		return "", err
	}
	messageID := recorderr.NewID()
	if err := transaction.AppendEventAt(ctx, tx, sessionID, "", "message.created", caption, "user", data, messageID, now); err != nil {
		return "", err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO message_artifacts(session_id,event_seq,artifact_id,position)
		SELECT ?1,event_seq,?3,1 FROM active_messages WHERE message_id=?2`, sessionID, messageID, artifact.ID)
	return messageID, err
}

func validVideoPath(filename string) bool {
	return len(filename) <= 512 && fs.ValidPath(filename) && strings.EqualFold(path.Ext(filename), ".mp4") &&
		!strings.ContainsAny(filename, "\\:") && !strings.ContainsFunc(filename, unicode.IsControl)
}

func validateVideoContent(content, thumbnail []byte) (media.VideoInfo, []byte, error) {
	info, err := media.InspectVideo(content)
	if err != nil {
		return media.VideoInfo{}, nil, fmt.Errorf("%w: %s", recorderr.ErrInvalid, err)
	}
	if err := media.ValidateThumbnail(thumbnail); err != nil {
		return media.VideoInfo{}, nil, fmt.Errorf("%w: %s", recorderr.ErrInvalid, err)
	}
	if len(thumbnail) == 0 {
		thumbnail = nil
	}
	return info, thumbnail, nil
}

func (s *ArtifactsStore) stream(ctx context.Context, sessionID, id string) (artifactsdata.StreamMetadata, []byte, error) {
	var digest []byte
	item, err := transaction.ScanArtifact(s.Pool.QueryRowContext(ctx, `SELECT `+transaction.ArtifactColumns+`,unhex(a.content_sha256) FROM active_artifacts a JOIN active_sessions s USING(session_id) WHERE a.session_id=?1 AND a.artifact_id=?2 AND a.content_sha256 IS NOT NULL AND s.archived_at IS NULL`, sessionID, id), &digest)
	return artifactsdata.StreamMetadata{Artifact: item, ETag: fmt.Sprintf("\"%x\"", digest)}, digest, err
}

func (s *ArtifactsStore) OpenArtifactFile(ctx context.Context, sessionID, id string) (artifactsdata.StreamMetadata, io.ReadSeekCloser, error) {
	item, digest, err := s.stream(ctx, sessionID, id)
	if err != nil || item.Status == artifactsdata.ArtifactDeleted {
		return item, nil, err
	}
	if s.Files == nil {
		return item, nil, artifactsdata.ErrFileMissing
	}
	file, err := s.Files.Open(item.MediaType, digest, item.Size)
	return item, file, err
}

func (s *ArtifactsStore) ArtifactStream(ctx context.Context, sessionID, id string) (artifactsdata.StreamMetadata, error) {
	item, _, err := s.stream(ctx, sessionID, id)
	if err == nil && item.MediaType != "video/mp4" && !strings.HasPrefix(item.MediaType, "audio/") {
		err = recorderr.ErrNotFound
	}
	return item, err
}

func (s *ArtifactsStore) VideoContent(ctx context.Context, sessionID, id string) ([]byte, error) {
	item, digest, err := s.stream(ctx, sessionID, id)
	if err != nil {
		return nil, err
	}
	if item.MediaType != "video/mp4" || item.Status != artifactsdata.ArtifactReady || item.Size > media.MaxVideoBytes {
		return nil, recorderr.ErrNotFound
	}
	return s.ReadFile(item.MediaType, digest, item.Size)
}
