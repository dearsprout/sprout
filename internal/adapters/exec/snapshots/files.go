package snapshots

import recorderr "github.com/dearsprout/sprout/internal/shared/record"

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	contract "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
	"image/png"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

// FileSnapshots owns browser image files. SQLite owns the task reference and
// session authorization. The image is durable before its reference is committed.
type FileSnapshots struct {
	mu       sync.Mutex
	root     *os.Root
	metadata contract.SnapshotMetadataStore
}

func NewFileSnapshots(metadata contract.SnapshotMetadataStore, assistantHome string) (*FileSnapshots, error) {
	if metadata == nil || !filepath.IsAbs(assistantHome) {
		return nil, recorderr.ErrInvalid
	}
	directory := filepath.Join(assistantHome, "browser")
	if err := os.MkdirAll(directory, 0700); err != nil {
		return nil, err
	}
	if info, err := os.Lstat(directory); err != nil || !info.IsDir() {
		return nil, recorderr.ErrInvalid
	}
	root, err := os.OpenRoot(directory)
	if err != nil {
		return nil, err
	}
	return &FileSnapshots{root: root, metadata: metadata}, nil
}
func (s *FileSnapshots) Close() error { return s.root.Close() }

func snapshotComponent(value string) bool {
	if len(value) == 0 || len(value) > 128 {
		return false
	}
	for _, c := range value {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			return false
		}
	}
	return true
}
func (s *FileSnapshots) filename(url, session, id string) (string, error) {
	name, ok := strings.CutPrefix(url, contract.SnapshotPrefix)
	parts := strings.Split(name, "/")
	if !ok || len(parts) != 3 || !snapshotComponent(parts[0]) || !snapshotComponent(parts[1]) || parts[0] != session || parts[1] != id || len(parts[2]) != 68 || !strings.HasSuffix(parts[2], ".png") {
		return "", recorderr.ErrInvalid
	}
	if _, err := hex.DecodeString(strings.TrimSuffix(parts[2], ".png")); err != nil {
		return "", recorderr.ErrInvalid
	}
	return name, nil
}
func (s *FileSnapshots) regularParents(name string) error {
	parts := strings.Split(name, "/")
	for i := range len(parts) - 1 {
		info, err := s.root.Lstat(strings.Join(parts[:i+1], "/"))
		if err != nil {
			return err
		}
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return recorderr.ErrInvalid
		}
	}
	return nil
}
func (s *FileSnapshots) readFile(name string, meta contract.ScreenshotMetadata) ([]byte, error) {
	if err := s.regularParents(name); err != nil {
		return nil, err
	}
	file, err := s.root.OpenFile(name, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if st, ok := info.Sys().(*syscall.Stat_t); !ok || st.Nlink != 1 {
		return nil, recorderr.ErrInvalid
	}
	if !info.Mode().IsRegular() || info.Size() != meta.Bytes || !meta.ValidByteSize() {
		return nil, recorderr.ErrInvalid
	}
	return io.ReadAll(io.LimitReader(file, meta.Bytes+1))
}
func (s *FileSnapshots) SaveBrowserSnapshot(ctx context.Context, session, id string, image []byte, tabs json.RawMessage) error {
	if !snapshotComponent(session) || !snapshotComponent(id) || len(image) == 0 || len(tabs) > 64<<10 {
		return recorderr.ErrInvalid
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(image))
	meta := contract.ScreenshotMetadata{Width: cfg.Width, Height: cfg.Height, Bytes: int64(len(image)), ContentType: "image/png"}
	if err != nil || !meta.ValidByteSize() || cfg.Width < 1 || cfg.Height < 1 || cfg.Width > 16384 || cfg.Height > 16384 || int64(cfg.Width)*int64(cfg.Height) > 32<<20 {
		return recorderr.ErrInvalid
	}
	if _, err = png.Decode(bytes.NewReader(image)); err != nil {
		return recorderr.ErrInvalid
	}
	var list []contract.Tab
	if err = json.Unmarshal(tabs, &list); err != nil {
		return recorderr.ErrInvalid
	}
	tab := json.RawMessage(`null`)
	for _, v := range list {
		if v.Active {
			tab, err = json.Marshal(v)
			if err != nil {
				return err
			}
			break
		}
	}
	digest := sha256.Sum256(image)
	hash := hex.EncodeToString(digest[:])
	name := path.Join(session, id, hash+".png")
	meta.URL, meta.UpdatedAtMS, meta.SHA256 = contract.SnapshotPrefix+name, time.Now().UnixMilli(), hash
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	previous, _, previousErr := s.metadata.BrowserSnapshotMetadata(ctx, session, id)
	// Metadata writes recheck ownership after the file write. A rejected write
	// leaves only an unreferenced file, collected later; it can never be served.
	if previousErr != nil && !errors.Is(previousErr, recorderr.ErrNotFound) {
		return previousErr
	}
	if err = s.root.MkdirAll(path.Dir(name), 0700); err != nil {
		return err
	}
	if err = s.regularParents(name); err != nil {
		return err
	}
	existing, readErr := s.readFile(name, meta)
	if readErr != nil || !bytes.Equal(existing, image) {
		temporary := path.Join(session, id, ".next-"+recorderr.NewID())
		file, err := s.root.OpenFile(temporary, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return err
		}
		defer s.root.Remove(temporary)
		_, err = file.Write(image)
		if err == nil {
			err = file.Sync()
		}
		err = errors.Join(err, file.Close())
		if err != nil {
			return err
		}
		if err = s.root.Rename(temporary, name); err != nil {
			return err
		}
		dir, err := s.root.Open(path.Dir(name))
		if err != nil {
			return err
		}
		err = dir.Sync()
		dir.Close()
		if err != nil {
			return err
		}
	}
	if err = s.metadata.SaveBrowserSnapshotMetadata(ctx, session, id, meta, tab); err != nil {
		return err
	}
	if previous.URL != "" && previous.URL != meta.URL {
		if old, err := s.filename(previous.URL, session, id); err == nil {
			_ = s.root.Remove(old)
		}
	}
	return nil
}
func (s *FileSnapshots) BrowserSnapshot(ctx context.Context, session, id string) (contract.StoredSnapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	meta, tab, err := s.metadata.BrowserSnapshotMetadata(ctx, session, id)
	if err != nil {
		return contract.StoredSnapshot{}, err
	}
	name, err := s.filename(meta.URL, session, id)
	if err != nil {
		return contract.StoredSnapshot{}, err
	}
	image, err := s.readFile(name, meta)
	if err != nil {
		return contract.StoredSnapshot{}, fmt.Errorf("%w: snapshot file unavailable", contract.ErrPreviewUnavailable)
	}
	digest := sha256.Sum256(image)
	if hex.EncodeToString(digest[:]) != meta.SHA256 {
		return contract.StoredSnapshot{}, contract.ErrPreviewUnavailable
	}
	tabs := json.RawMessage(`[]`)
	if len(tab) > 0 && string(tab) != "null" {
		tabs = append(append(json.RawMessage{'['}, tab...), ']')
	}
	return contract.StoredSnapshot{PNG: image, SHA256: meta.SHA256, Width: meta.Width, Height: meta.Height, CapturedAt: time.UnixMilli(meta.UpdatedAtMS), TabsJSON: tabs}, nil
}

// Collect removes only unreferenced generated files. Archived task references
// remain live; unrelated files and symlinks are never traversed or removed.
func (s *FileSnapshots) Collect(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	refs, err := s.metadata.BrowserSnapshotReferences(ctx)
	if err != nil {
		return err
	}
	keep := map[string]bool{}
	for _, url := range refs {
		keep[url] = true
	}
	return fs.WalkDir(s.root.FS(), ".", func(name string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return nil
		}
		parts := strings.Split(name, "/")
		if len(parts) != 3 {
			return nil
		}
		valid, err := s.filename(contract.SnapshotPrefix+name, parts[0], parts[1])
		if err != nil {
			return nil
		}
		if !keep[contract.SnapshotPrefix+valid] {
			return s.root.Remove(valid)
		}
		return nil
	})
}
