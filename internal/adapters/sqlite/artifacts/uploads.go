package artifacts

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	"github.com/dearsprout/sprout/internal/capabilities/imaging"
	artifactsdata "github.com/dearsprout/sprout/internal/features/artifacts/contract"
	"github.com/dearsprout/sprout/internal/shared/media"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	"image"
	"io/fs"
	"net/http"
	"path"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

func (s *ArtifactsStore) StageUpload(ctx context.Context, input artifactsdata.UploadInput) (artifactsdata.Upload, bool, error) {
	input.RequestID = strings.TrimSpace(input.RequestID)
	input.Name = strings.TrimSpace(input.Name)
	if input.RequestID == "" || !utf8.ValidString(input.RequestID) || utf8.RuneCountInString(input.RequestID) > 128 ||
		strings.ContainsFunc(input.RequestID, unicode.IsControl) || input.Name == "." ||
		!utf8.ValidString(input.Name) || len(input.Name) > 240 || path.Base(input.Name) != input.Name ||
		!fs.ValidPath(input.Name) || strings.ContainsAny(input.Name, "\\:") || strings.ContainsFunc(input.Name, unicode.IsControl) ||
		len(input.Content) == 0 {
		return artifactsdata.Upload{}, false, recorderr.ErrInvalid
	}

	hash := sha256.New()
	fmt.Fprintf(hash, "%s\x00", input.Name)
	bodyHash, thumbHash := sha256.Sum256(input.Content), sha256.Sum256(input.Thumbnail)
	hash.Write(bodyHash[:])
	hash.Write(thumbHash[:])
	signature := hash.Sum(nil)

	// Recheck the receipt inside the write transaction after validating media.
	// Already accepted retries do not have to decode or resize the same file.
	now := time.Now().UTC()
	query := `SELECT ` + transaction.UploadColumns + `,unhex(request_sha256) FROM uploads
		WHERE request_id=?1 AND (is_consumed=1 OR expires_at>?2)`
	var previous []byte
	receipt, err := transaction.ScanUpload(s.Pool.QueryRowContext(ctx, query, input.RequestID, common.TimeBind(now)), &previous)
	if err == nil {
		if !bytes.Equal(previous, signature) {
			return artifactsdata.Upload{}, false, recorderr.ErrConflict
		}
		return receipt, false, nil
	}
	if !errors.Is(err, recorderr.ErrNotFound) {
		return artifactsdata.Upload{}, false, err
	}

	draft, err := validateUpload(input)
	if err != nil {
		return artifactsdata.Upload{}, false, err
	}
	if draft.Kind == "video" {
		draft.Thumbnail = s.videoThumbnail(ctx, draft.Content, draft.Thumbnail)
	}
	var created bool
	err = s.Write(ctx, func(tx *common.Tx) error {
		now := time.Now().UTC().Truncate(time.Microsecond)
		receipt, err = transaction.ScanUpload(tx.QueryRowContext(ctx, query, input.RequestID, common.TimeBind(now)), &previous)
		if err == nil {
			if !bytes.Equal(previous, signature) {
				return recorderr.ErrConflict
			}
			return nil
		}
		if !errors.Is(err, recorderr.ErrNotFound) {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM uploads WHERE request_id=?1 AND is_consumed=0 AND expires_at<=?2`,
			input.RequestID, common.TimeBind(now)); err != nil {
			return err
		}
		var digest []byte
		if draft.Kind == "video" {
			digest = bodyHash[:]
		}
		receipt, err = transaction.ScanUpload(tx.QueryRowContext(ctx, `INSERT INTO uploads
			(upload_id,request_id,request_sha256,kind,name,media_type,content_bytes,width,height,has_thumbnail,duration_ms,expires_at,content,thumbnail,content_sha256)
			VALUES(?1,?2,?3,?4,?5,?6,?7,?8,?9,?10,?11,?12,?13,?14,?15) RETURNING `+transaction.UploadColumns,
			"upl_"+recorderr.NewID(), input.RequestID, common.SHA256Bind(signature), draft.Kind, input.Name, draft.MediaType,
			len(draft.Content), draft.Width, draft.Height, len(draft.Thumbnail) != 0, draft.DurationMS,
			common.TimeBind(now.Add(artifactsdata.UploadLifetime)), draft.Content, draft.Thumbnail, common.SHA256Bind(digest)))
		created = err == nil
		return err
	})
	return receipt, created, err
}

func validateUpload(input artifactsdata.UploadInput) (transaction.UploadDraft, error) {
	draft := transaction.UploadDraft{Content: input.Content}
	if len(input.Content) > media.MaxVideoBytes || len(input.Thumbnail) > media.MaxThumbnailBytes {
		return draft, artifactsdata.ErrUploadTooLarge
	}
	detected := http.DetectContentType(input.Content)
	if detected == "video/mp4" || len(input.Content) >= 8 && string(input.Content[4:8]) == "ftyp" {
		info, cover, err := validateVideoContent(input.Content, input.Thumbnail)
		if err != nil {
			return draft, err
		}
		draft.Kind, draft.MediaType = "video", artifactsdata.VideoMediaType
		draft.Thumbnail = cover
		draft.DurationMS, draft.Width, draft.Height = info.DurationMS, info.Width, info.Height
		return draft, nil
	}
	if len(input.Thumbnail) != 0 {
		return draft, fmt.Errorf("%w: thumbnail requires MP4", recorderr.ErrInvalid)
	}
	switch detected {
	case "image/jpeg", "image/png", "image/webp", "image/gif":
		draft.Kind = "image"
		if len(input.Content) > media.MaxImageBytes {
			return draft, artifactsdata.ErrUploadTooLarge
		}
		if detected == "image/gif" || detected == "image/webp" {
			var err error
			draft.Content, err = media.UploadImagePNG(draft.Content)
			if errors.Is(err, media.ErrUploadImageTooLarge) {
				return draft, artifactsdata.ErrUploadTooLarge
			}
			if err != nil {
				return draft, fmt.Errorf("%w: %s", recorderr.ErrInvalid, err)
			}
		}
		var err error
		draft.MediaType, draft.Thumbnail, err = imaging.ImportImage(draft.Content)
		if err != nil {
			return draft, fmt.Errorf("%w: %s", recorderr.ErrInvalid, err)
		}
		cfg, _, err := image.DecodeConfig(bytes.NewReader(draft.Content))
		if err != nil {
			return draft, recorderr.ErrInvalid
		}
		draft.Width, draft.Height = cfg.Width, cfg.Height
	case "text/plain; charset=utf-8":
		if len(input.Content) > artifactsdata.MaxWorkspaceTextBytes {
			return draft, artifactsdata.ErrUploadTooLarge
		}
		if !utf8.Valid(input.Content) || strings.ContainsRune(string(input.Content), 0) {
			return draft, artifactsdata.ErrUploadType
		}
		draft.Kind, draft.MediaType = "file", "text/plain"
		if ext := strings.ToLower(path.Ext(input.Name)); ext == ".md" || ext == ".markdown" {
			draft.MediaType = "text/markdown"
		}
	default:
		return draft, artifactsdata.ErrUploadType
	}
	return draft, nil
}

func (s *ArtifactsStore) UploadThumbnail(ctx context.Context, id string) ([]byte, error) {
	var cover []byte
	err := s.Pool.QueryRowContext(ctx, `SELECT thumbnail FROM uploads
		WHERE upload_id=?1 AND is_consumed=0 AND expires_at>?2 AND thumbnail IS NOT NULL`, id, common.TimeBind(time.Now().UTC())).Scan(&cover)
	return cover, transaction.Missing(err)
}

func (s *ArtifactsStore) DeleteUpload(ctx context.Context, id string) error {
	return s.Write(ctx, func(tx *common.Tx) error {
		var consumed bool
		err := tx.QueryRowContext(ctx, `SELECT is_consumed FROM uploads WHERE upload_id=?1`, id).Scan(&consumed)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if consumed {
			return recorderr.ErrConflict
		}
		_, err = tx.ExecContext(ctx, `DELETE FROM uploads WHERE upload_id=?1`, id)
		return err
	})
}

func (s *ArtifactsStore) PruneUploads(ctx context.Context, now time.Time) error {
	return s.Write(ctx, func(tx *common.Tx) error {
		_, err := tx.ExecContext(ctx, `DELETE FROM uploads WHERE is_consumed=0 AND expires_at<=?1`, common.TimeBind(now.UTC()))
		return err
	})
}
