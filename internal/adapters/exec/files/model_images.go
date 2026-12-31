package files

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	workspacefs "github.com/dearsprout/sprout/internal/capabilities/sandbox/files"
	documentcontract "github.com/dearsprout/sprout/internal/shared/document"
	"github.com/dearsprout/sprout/internal/shared/media"
	"image"
	"io"
	"os"
	"path"
	"strings"
	"syscall"
)

func imagePath(p string) bool {
	switch strings.ToLower(path.Ext(p)) {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp":
		return true
	}
	return false
}

func imageKey(session, sum string) string {
	return "model-image-" + digest([]byte(session+"\x00"+sum))
}

// ReadContentForModel is the typed model tool boundary. HTTP byte reads and
// ReadForModel's text-only callers retain their separate contracts.
func (s *Service) ReadContentForModel(ctx context.Context, session, p string, offset, limit int64) (workspacefs.ModelRead, error) {
	if session == "" || offset < 1 || limit < 1 || limit > 10000 {
		return workspacefs.ModelRead{}, workspacefs.ErrInvalid
	}
	p, err := s.paths.ModelPath(p)
	if err != nil {
		return workspacefs.ModelRead{}, err
	}
	s.mu.RLock()
	if err = ctx.Err(); err != nil {
		s.mu.RUnlock()
		return workspacefs.ModelRead{}, err
	}
	info, err := s.statLocked(p)
	if err != nil {
		s.mu.RUnlock()
		return workspacefs.ModelRead{}, err
	}
	if info.Kind == "directory" {
		text, err := s.modelDirectoryLocked(ctx, p)
		s.mu.RUnlock()
		return workspacefs.ModelRead{Text: text}, err
	}
	data, version, err := s.modelDocumentLocked(p)
	if err != nil {
		s.mu.RUnlock()
		return workspacefs.ModelRead{}, err
	}
	_, format, _ := image.DecodeConfig(bytes.NewReader(data))
	if format != "png" && format != "jpeg" && format != "gif" && format != "webp" {
		if documentcontract.Candidate(p, data) {
			s.mu.RUnlock()
			return s.readModelDocument(ctx, session, p, data, version, offset, limit)
		}
		defer s.mu.RUnlock()
		if imagePath(p) || !workspacefs.ModelPlainText(p, data) {
			return workspacefs.ModelRead{}, workspacefs.ErrUnsupported
		}
		text, err := s.modelTextLocked(session, p, data, version, offset, limit)
		return workspacefs.ModelRead{Text: text}, err
	}
	defer s.mu.RUnlock()
	if offset != 1 {
		return workspacefs.ModelRead{}, workspacefs.ErrInvalid
	}
	img, firstFrame, err := media.PrepareModelImage(data)
	if err != nil {
		return workspacefs.ModelRead{}, workspacefs.ErrUnsupported
	}
	if err = ctx.Err(); err != nil {
		return workspacefs.ModelRead{}, err
	}
	if err = saveModelBytes(s.images, imageKey(session, img.SHA256), img.Data); err != nil {
		return workspacefs.ModelRead{}, err
	}
	if err = s.saveModelRecord(modelReadKey(session, p), modelReadReceipt{Version: version}); err != nil {
		return workspacefs.ModelRead{}, err
	}
	img.Data = nil
	text := fmt.Sprintf("Read image %s (%s, %d × %d). Image content is attached to this tool result.", path.Join(s.paths.AssistantHome, p), img.MediaType, img.Width, img.Height)
	if firstFrame {
		text += " GIF: only the first frame is shown; animation has not been inspected."
	}
	return workspacefs.ModelRead{Text: text, Images: []media.ModelImage{img}}, nil
}

// ResolveModelImage never rereads the mutable user path. A cross-session,
// missing or corrupted snapshot fails explicitly rather than changing context.
func (s *Service) ResolveModelImage(ctx context.Context, session string, ref media.ModelImage) (media.ModelImage, error) {
	if session == "" || len(ref.SHA256) != 64 || ref.Bytes < 1 || ref.Bytes > media.MaxImageBytes {
		return media.ModelImage{}, workspacefs.ErrInvalid
	}
	if _, err := hex.DecodeString(ref.SHA256); err != nil {
		return media.ModelImage{}, workspacefs.ErrInvalid
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return media.ModelImage{}, err
	}
	f, err := s.images.OpenFile(imageKey(session, ref.SHA256), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return media.ModelImage{}, errors.New("image snapshot is unavailable in this conversation")
	}
	defer f.Close()
	info, err := safeRegular(f)
	if err != nil || info.Size() != int64(ref.Bytes) {
		return media.ModelImage{}, workspacefs.ErrConflict
	}
	data, err := io.ReadAll(io.LimitReader(f, media.MaxImageBytes+1))
	if err != nil {
		return media.ModelImage{}, err
	}
	if digest(data) != ref.SHA256 {
		return media.ModelImage{}, workspacefs.ErrConflict
	}
	// Validate declared metadata without decoding the entire snapshot again.
	if !media.ValidModelImage(ref, data) {
		return media.ModelImage{}, workspacefs.ErrConflict
	}
	ref.Data = data
	return ref, nil
}

// SaveModelImage stores a host-produced snapshot in the same session-scoped
// private cache as file reads. Only metadata crosses the checkpoint boundary.
func (s *Service) SaveModelImage(ctx context.Context, session string, img media.ModelImage) (media.ModelImage, error) {
	if session == "" || !media.ValidModelImage(img, img.Data) || digest(img.Data) != img.SHA256 {
		return media.ModelImage{}, workspacefs.ErrInvalid
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return media.ModelImage{}, err
	}
	if err := saveModelBytes(s.images, imageKey(session, img.SHA256), img.Data); err != nil {
		return media.ModelImage{}, err
	}
	img.Data = nil
	return img, nil
}
