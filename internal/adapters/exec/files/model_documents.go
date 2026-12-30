package files

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	workspacefs "github.com/dearsprout/sprout/internal/capabilities/sandbox/files"
	documentcontract "github.com/dearsprout/sprout/internal/shared/document"
	"io"
	"io/fs"
	"os"
	"path"
	"strings"
	"syscall"
	"unicode/utf8"
)

func (s *Service) HasDocumentReader() bool { return s.documents != nil }

func (s *Service) readModelDocument(ctx context.Context, session, p string, data []byte, version string, offset, limit int64) (workspacefs.ModelRead, error) {
	if !s.HasDocumentReader() {
		return workspacefs.ModelRead{}, documentcontract.ErrNotIncluded
	}
	hint := strings.TrimPrefix(strings.ToLower(path.Ext(p)), ".")
	if len(hint) > 12 {
		hint = ""
	}
	for _, c := range hint {
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9') {
			hint = ""
			break
		}
	}
	key := "model-doc-" + digest([]byte("anydoc-0.1.7/pdf-0.1.8/calamine-0.36.1/v2\x00"+session+"\x00"+hint+"\x00"+digest(data)))
	s.mu.Lock()
	converted, err := s.cachedDocumentLocked(key)
	s.mu.Unlock()
	if errors.Is(err, fs.ErrNotExist) {
		var markdown string
		markdown, err = s.documents.Convert(ctx, data, hint)
		if err != nil {
			return workspacefs.ModelRead{}, err
		}
		converted = []byte(markdown)
		if err = ctx.Err(); err != nil {
			return workspacefs.ModelRead{}, err
		}
		s.mu.Lock()
		if s.documentCache != "" {
			err = s.saveDocumentLocked(key, documentCache{Markdown: markdown, SHA256: digest(converted)})
		}
		s.mu.Unlock()
	}
	if err != nil {
		return workspacefs.ModelRead{}, err
	}
	if err = ctx.Err(); err != nil {
		return workspacefs.ModelRead{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	text, err := s.modelTextLocked(session, p, converted, version, offset, limit)
	return workspacefs.ModelRead{Text: text}, err
}

type documentCache struct {
	Markdown string `json:"markdown"`
	SHA256   string `json:"sha256"`
}

func (s *Service) saveDocumentLocked(key string, entry documentCache) error {
	if err := os.MkdirAll(s.documentCache, 0700); err != nil {
		return err
	}
	dir, err := os.OpenRoot(s.documentCache)
	if err != nil {
		return err
	}
	defer dir.Close()
	encoded, err := json.Marshal(entry)
	if err != nil {
		return err
	}
	return saveModelBytes(dir, key, encoded)
}

func (s *Service) cachedDocumentLocked(key string) ([]byte, error) {
	if s.documentCache == "" {
		return nil, fs.ErrNotExist
	}
	dir, err := os.OpenRoot(s.documentCache)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	f, err := dir.OpenFile(key, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := safeRegular(f)
	if err != nil {
		return nil, err
	}
	if info.Size() > documentcontract.MaxOutput*6+1024 {
		return nil, workspacefs.ErrTooLarge
	}
	encoded, err := io.ReadAll(io.LimitReader(f, documentcontract.MaxOutput*6+1025))
	if err != nil {
		return nil, err
	}
	var cached documentCache
	if len(encoded) > documentcontract.MaxOutput*6+1024 || json.Unmarshal(encoded, &cached) != nil {
		return nil, workspacefs.ErrInvalid
	}
	data := []byte(cached.Markdown)
	if digest(data) != cached.SHA256 {
		return nil, workspacefs.ErrConflict
	}
	if len(data) > documentcontract.MaxOutput || !utf8.Valid(data) || bytes.ContainsRune(data, 0) || len(bytes.TrimSpace(data)) == 0 {
		return nil, workspacefs.ErrInvalid
	}
	return data, nil
}
