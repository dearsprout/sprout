package files

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"strings"
	"sync"
	"syscall"
	"unicode/utf8"

	workspacefs "github.com/dearsprout/sprout/internal/capabilities/sandbox/files"
	"github.com/dearsprout/sprout/internal/shared/record"
	"github.com/google/uuid"
)

type Service struct {
	changed       record.Signal
	mu            sync.RWMutex
	paths         workspacefs.Paths
	root          *os.Root
	private       *os.Root
	images        *os.Root
	documentCache string
	persona       workspacefs.PersonaStore
	documents     workspacefs.DocumentReader
	epoch         string
	seq           uint64
	events        []workspacefs.Event
	snapshot      map[string]string
	subscriptions map[string]*subscription
}

type Option func(*Service)

func WithUserHome(home string) Option       { return func(s *Service) { s.paths.UserHome = home } }
func (s *Service) Paths() workspacefs.Paths { return s.paths }

func WithDocumentCache(dir string) Option { return func(s *Service) { s.documentCache = dir } }

func WithDocumentReader(reader workspacefs.DocumentReader) Option {
	return func(s *Service) { s.documents = reader }
}

func Open(root, private string, persona workspacefs.PersonaStore, options ...Option) (*Service, error) {
	for _, dir := range []string{root, private, path.Join(private, "receipts"), path.Join(private, "images")} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			return nil, err
		}
		if st, err := os.Lstat(dir); err != nil || !st.IsDir() {
			return nil, errors.New("workspace directory must be a real directory")
		}
	}
	r, err := os.OpenRoot(root)
	if err != nil {
		return nil, err
	}
	p, err := os.OpenRoot(path.Join(private, "receipts"))
	if err != nil {
		r.Close()
		return nil, err
	}
	images, err := os.OpenRoot(path.Join(private, "images"))
	if err != nil {
		p.Close()
		r.Close()
		return nil, err
	}
	s := &Service{images: images, paths: workspacefs.Paths{AssistantHome: r.Name()}, root: r, private: p, persona: persona, epoch: uuid.NewString(), subscriptions: map[string]*subscription{}}
	for _, option := range options {
		option(s)
	}
	for _, dir := range []string{"workspace/user", "workspace/your_files", "transcripts", "apps", "tmp"} {
		if _, err = s.validate(dir, false); err != nil {
			s.Close()
			return nil, err
		}
		if err = r.MkdirAll(dir, 0700); err != nil {
			s.Close()
			return nil, err
		}
	}
	s.snapshot = map[string]string{}
	if err = s.scanLocked(context.Background(), false); err != nil {
		// A listing budget or unreadable external entry must not take down the
		// daemon. Exact-path reads remain available, scans report degradation.
		s.emitLocked("", "rescan_failed", true)
	}
	return s, nil
}

func (s *Service) Close() error {
	return errors.Join(s.root.Close(), s.private.Close(), s.images.Close())
}

func (s *Service) validate(p string, write bool) (string, error) {
	p, err := workspacefs.Normalize(p)
	if err != nil {
		return "", err
	}
	if write && workspacefs.Immutable(p) {
		return "", workspacefs.ErrForbidden
	}
	// Reject symbolic links in every existing component. os.Root also enforces
	// containment if a local writer races this check. File opens use NOFOLLOW.
	current := ""
	for _, part := range strings.Split(p, "/") {
		current = path.Join(current, part)
		info, e := s.root.Lstat(current)
		if errors.Is(e, fs.ErrNotExist) {
			break
		}
		if e != nil {
			return "", e
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return "", workspacefs.ErrForbidden
		}
	}
	return p, nil
}

func entry(p string, info fs.FileInfo) workspacefs.Entry {
	kind := "other"
	if info.IsDir() {
		kind = "directory"
	} else if info.Mode().IsRegular() {
		kind = "file"
	}
	return workspacefs.Entry{ModifiedNS: info.ModTime().UnixNano(), Name: path.Base(p), Path: p, Kind: kind, Size: info.Size(), ModifiedMS: info.ModTime().UnixMilli(), ReadOnly: workspacefs.Immutable(p) || kind == "other"}
}

func safeRegular(f *os.File) (fs.FileInfo, error) {
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, workspacefs.ErrForbidden
	}
	if st, ok := info.Sys().(*syscall.Stat_t); ok && st.Nlink > 1 {
		return nil, workspacefs.ErrForbidden
	}
	return info, nil
}

func (s *Service) statLocked(p string) (workspacefs.Entry, error) {
	p, err := s.validate(p, false)
	if err != nil {
		return workspacefs.Entry{}, err
	}
	if id := workspacefs.PersonaID(p); id != "" {
		if s.persona == nil {
			return workspacefs.Entry{}, fs.ErrNotExist
		}
		d, err := s.persona.ReadPersonaDocument(id)
		if err != nil {
			return workspacefs.Entry{}, err
		}
		if !d.Exists {
			return workspacefs.Entry{}, fs.ErrNotExist
		}
		e := workspacefs.Entry{Name: p, Path: p, Kind: "file", Size: int64(len(d.Markdown)), Version: d.Version, ReadOnly: !d.Editable}
		if d.ModifiedAt != nil {
			e.ModifiedMS = d.ModifiedAt.UnixMilli()
			e.ModifiedNS = d.ModifiedAt.UnixNano()
		}
		return e, nil
	}
	info, err := s.root.Lstat(p)
	if err != nil {
		return workspacefs.Entry{}, err
	}
	return entry(p, info), nil
}

func (s *Service) Stat(p string) (workspacefs.Entry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.statLocked(p)
}

// OpenFile returns a confined, regular file handle, independent of later renames.
func (s *Service) OpenFile(p string) (workspacefs.File, workspacefs.Entry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, err := s.validate(p, false)
	if err != nil {
		return nil, workspacefs.Entry{}, err
	}
	if workspacefs.PersonaID(p) != "" {
		return nil, workspacefs.Entry{}, workspacefs.ErrUnsupported
	}
	f, err := s.root.OpenFile(p, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, workspacefs.Entry{}, err
	}
	info, err := safeRegular(f)
	if err != nil {
		f.Close()
		return nil, workspacefs.Entry{}, err
	}
	return f, entry(p, info), nil
}

func (s *Service) Read(q workspacefs.ReadRequest) (workspacefs.ReadResult, error) {
	if q.Offset < 0 || q.Len < 0 || q.Len > workspacefs.MaxReadBytes {
		return workspacefs.ReadResult{}, workspacefs.ErrInvalid
	}
	if q.Len == 0 {
		q.Len = workspacefs.MaxReadBytes
	}
	p, err := workspacefs.Normalize(q.Path)
	if err != nil {
		return workspacefs.ReadResult{}, err
	}
	var data []byte
	var size int64
	var version string
	if id := workspacefs.PersonaID(p); id != "" {
		if s.persona == nil {
			return workspacefs.ReadResult{}, fs.ErrNotExist
		}
		d, e := s.persona.ReadPersonaDocument(id)
		if e != nil {
			return workspacefs.ReadResult{}, e
		}
		if !d.Exists {
			return workspacefs.ReadResult{}, fs.ErrNotExist
		}
		size = int64(len(d.Markdown))
		version = d.Version
		if q.Offset < size {
			data = []byte(d.Markdown[q.Offset : q.Offset+min(q.Len, size-q.Offset)])
		}
	} else {
		f, e, err := s.OpenFile(p)
		if err != nil {
			return workspacefs.ReadResult{}, err
		}
		defer f.Close()
		size = e.Size
		if q.Offset < size {
			data, err = io.ReadAll(io.NewSectionReader(f, q.Offset, min(q.Len, size-q.Offset)))
			if err != nil {
				return workspacefs.ReadResult{}, err
			}
		}
	}
	result := workspacefs.ReadResult{Path: p, Offset: q.Offset, Len: int64(len(data)), EOF: q.Offset >= size || int64(len(data)) >= size-q.Offset, DataBase64: base64.StdEncoding.EncodeToString(data), Version: version}
	if utf8.Valid(data) {
		t := string(data)
		result.Text = &t
	}
	return result, nil
}

func digest(data []byte) string { h := sha256.Sum256(data); return hex.EncodeToString(h[:]) }

func fingerprint(e workspacefs.Entry) string {
	return fmt.Sprintf("%s/%d/%d/%s", e.Kind, e.Size, e.ModifiedNS, e.Version)
}

func (s *Service) openDir(p string) (*os.File, error) {
	f, err := s.root.OpenFile(p, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, err
	}
	if !info.IsDir() {
		f.Close()
		return nil, workspacefs.ErrInvalid
	}
	return f, nil
}
