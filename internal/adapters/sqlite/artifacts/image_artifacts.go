package artifacts

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	"github.com/dearsprout/sprout/internal/capabilities/imaging"
	artifactsdata "github.com/dearsprout/sprout/internal/features/artifacts/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	"io/fs"
	"path"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

func (s *ArtifactsStore) ImportImage(ctx context.Context, sessionID string, input artifactsdata.ImageImport) (artifactsdata.ImageImportResult, bool, error) {
	input.RequestID = strings.TrimSpace(input.RequestID)
	input.Name = strings.TrimSpace(input.Name)
	input.Caption = strings.TrimSpace(input.Caption)
	if input.RequestID == "" || !utf8.ValidString(input.RequestID) ||
		utf8.RuneCountInString(input.RequestID) > 128 || strings.ContainsFunc(input.RequestID, unicode.IsControl) {
		return artifactsdata.ImageImportResult{}, false, fmt.Errorf("%w: invalid image request ID", recorderr.ErrInvalid)
	}
	if !utf8.ValidString(input.Name) || len(input.Name) > 240 || path.Base(input.Name) != input.Name || !fs.ValidPath(input.Name) || strings.ContainsAny(input.Name, "\\:") || strings.ContainsFunc(input.Name, unicode.IsControl) {
		return artifactsdata.ImageImportResult{}, false, fmt.Errorf("%w: invalid image filename", recorderr.ErrInvalid)
	}
	if !utf8.ValidString(input.Caption) || len(input.Caption) > 64<<10 || strings.ContainsRune(input.Caption, 0) {
		return artifactsdata.ImageImportResult{}, false, fmt.Errorf("%w: invalid image caption", recorderr.ErrInvalid)
	}

	mediaType, thumbnail, err := imaging.ImportImage(input.Content)
	if err != nil {
		return artifactsdata.ImageImportResult{}, false, fmt.Errorf("%w: %s", recorderr.ErrInvalid, err)
	}
	ext := strings.ToLower(path.Ext(input.Name))
	if (mediaType == "image/png" && ext != ".png") || (mediaType == "image/jpeg" && ext != ".jpg" && ext != ".jpeg") {
		return artifactsdata.ImageImportResult{}, false, fmt.Errorf("%w: filename must match image format", recorderr.ErrInvalid)
	}
	digest := sha256.Sum256(input.Content)
	hash := sha256.New()
	fmt.Fprintf(hash, "%s\x00%s\x00%t\x00", input.Name, input.Caption, input.AttachToChat)
	hash.Write(digest[:])
	signature := hash.Sum(nil)

	var result artifactsdata.ImageImportResult
	var created bool
	err = s.Write(ctx, func(tx *common.Tx) error {
		var openSession string
		if err := tx.QueryRowContext(ctx, `SELECT session_id FROM active_sessions
			WHERE session_id=?1 AND archived_at IS NULL`, sessionID).Scan(&openSession); err != nil {
			return transaction.Missing(err)
		}
		var previous []byte
		item, err := transaction.ScanArtifact(tx.QueryRowContext(ctx, `SELECT `+transaction.ArtifactColumns+`,unhex(i.request_sha256),COALESCE(i.message_id,'')
			FROM image_imports i JOIN active_artifacts a USING(session_id,artifact_id)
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
		sum, err := tx.StoreFile(mediaType, input.Content)
		if err != nil {
			return err
		}
		item, err = transaction.ScanArtifact(tx.QueryRowContext(ctx, `INSERT INTO artifacts AS a
			(session_id,artifact_id,path,media_type,content_bytes,modified_at,content_sha256,thumbnail)
			VALUES(?1,?2,?3,?4,?5,?6,?7,?8) RETURNING `+transaction.ArtifactReturningColumns,
			sessionID, id, filename, mediaType, len(input.Content), common.TimeBind(now), common.SHA256Bind(sum), thumbnail))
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
		if _, err := tx.ExecContext(ctx, `INSERT INTO image_imports
			(session_id,request_id,request_sha256,artifact_id,message_id)
			VALUES(?1,?2,?3,?4,NULLIF(?5,''))`, sessionID, input.RequestID, common.SHA256Bind(signature), item.ID, result.MessageID); err != nil {
			return err
		}
		result.Artifact = item
		created = true
		return nil
	})
	if err != nil {
		return artifactsdata.ImageImportResult{}, false, err
	}
	return result, created, nil
}
