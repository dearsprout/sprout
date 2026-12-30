package files

import (
	"context"
	"errors"
	"github.com/dearsprout/sprout/internal/capabilities/sandbox/persona"
	"github.com/dearsprout/sprout/internal/shared/fileerr"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	"io/fs"
	"path"
	"strings"

	"unicode/utf8"
)

const (
	MaxFileBytes = 32 << 20
	MaxReadBytes = 4 << 20
	MaxEntries   = 10000
	MaxBatch     = 64
)

var (
	ErrUnavailable = errors.New("unavailable")
	ErrInvalid     = errors.New("invalid_params")
	ErrForbidden   = errors.New("forbidden")
	ErrConflict    = errors.New("already_exists")
	ErrTooLarge    = errors.New("too_large")
	ErrUnsupported = errors.New("unsupported_format")
)

type Entry struct {
	ModifiedNS int64  `json:"-"`
	Name       string `json:"name"`
	Path       string `json:"path"`
	Kind       string `json:"kind"`
	Size       int64  `json:"size"`
	ModifiedMS int64  `json:"modified_ms"`
	ReadOnly   bool   `json:"read_only"`
	Version    string `json:"version,omitempty"`
	Error      string `json:"error,omitempty"`
}

type ReadRequest struct {
	Path   string `json:"path"`
	Offset int64  `json:"offset"`
	Len    int64  `json:"len"`
}

type ReadResult struct {
	Path       string  `json:"path"`
	Offset     int64   `json:"offset"`
	Len        int64   `json:"len"`
	EOF        bool    `json:"eof"`
	DataBase64 string  `json:"data_base64"`
	Text       *string `json:"text,omitempty"`
	Version    string  `json:"version,omitempty"`
	Error      string  `json:"error,omitempty"`
}

type WriteRequest struct {
	Path         string  `json:"path"`
	Text         *string `json:"text"`
	DataBase64   *string `json:"data_base64"`
	Overwrite    bool    `json:"overwrite"`
	Append       bool    `json:"append"`
	CreateParent bool    `json:"create_parent"`
	Version      string  `json:"version"`
}

type WriteResult struct {
	Path         string `json:"path"`
	BytesWritten int    `json:"bytes_written"`
	Append       bool   `json:"append"`
	Version      string `json:"version,omitempty"`
}

type Query struct {
	Path        string
	Directories []string
	Extensions  []string
	Contains    string
	Limit       int
	Offset      int
	SinceMS     int64
}

type Page struct {
	Path    string  `json:"path,omitempty"`
	Entries []Entry `json:"entries"`
	Total   int     `json:"total"`
	HasMore bool    `json:"has_more"`
}

// Open owns two directory handles. The caller must cancel Watch before Close.
type DocumentReader interface {
	Convert(context.Context, []byte, string) (string, error)
}

func Normalize(p string) (string, error) {
	if p == "" {
		return ".", nil
	}
	if len(p) > 1024 || !utf8.ValidString(p) || strings.ContainsAny(p, "\\:\x00\r\n\t") || strings.HasPrefix(p, "/") {
		return "", ErrInvalid
	}
	if p == "~" {
		p = "."
	}
	p = strings.TrimPrefix(p, "~/")
	for _, v := range strings.Split(p, "/") {
		if v == ".." || strings.HasPrefix(strings.ToLower(v), ".sprout-") {
			return "", ErrForbidden
		}
	}
	p = path.Clean(p)
	parts := strings.Split(p, "/")
	if strings.EqualFold(parts[0], "workspace") {
		parts[0] = "workspace"
		if len(parts) > 1 && (strings.EqualFold(parts[1], "user") || strings.EqualFold(parts[1], "your_files")) {
			parts[1] = strings.ToLower(parts[1])
		}
	}
	if strings.EqualFold(parts[0], "browser") {
		return "", ErrForbidden
	}
	if strings.EqualFold(parts[0], "transcripts") {
		parts[0] = "transcripts"
	}
	p = strings.Join(parts, "/")
	for _, id := range persona.IDs() {
		name := id.Filename()
		if strings.EqualFold(parts[0], name) {
			if len(parts) != 1 {
				return "", ErrForbidden
			}
			p = name
			break
		}
	}
	if !fs.ValidPath(p) {
		return "", ErrInvalid
	}
	return p, nil
}

func PersonaID(p string) persona.PersonaDocumentID {
	for _, id := range persona.IDs() {
		if p == id.Filename() {
			return id
		}
	}
	return ""
}

func PersonaNames() []string { return persona.Filenames() }

// Daily logs can only be changed by the journal writer.
func MemoryPath(p string) bool {
	root, _, _ := strings.Cut(p, "/")
	return strings.EqualFold(root, "memory")
}

func Immutable(p string) bool {
	p = strings.ToLower(p)
	return MemoryPath(p) || p == "." || p == "workspace" || p == "workspace/user" || p == "workspace/your_files" || p == "transcripts" || strings.HasPrefix(p, "transcripts/")
}

func Code(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, ErrInvalid), errors.Is(err, recorderr.ErrInvalid), errors.Is(err, fileerr.ENOTDIR):
		return "invalid_params"
	case errors.Is(err, ErrForbidden), errors.Is(err, fs.ErrPermission), errors.Is(err, fileerr.ELOOP), errors.Is(err, fileerr.EISDIR):
		return "forbidden"
	case errors.Is(err, ErrConflict), errors.Is(err, fs.ErrExist), errors.Is(err, persona.ErrPersonaDocumentChanged), errors.Is(err, fileerr.ENOTEMPTY):
		return "already_exists"
	case errors.Is(err, fs.ErrNotExist), errors.Is(err, recorderr.ErrNotFound):
		return "not_found"
	case errors.Is(err, ErrTooLarge):
		return "too_large"
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded), errors.Is(err, ErrUnavailable):
		return "unavailable"
	case errors.Is(err, ErrUnsupported):
		return "unsupported_format"
	default:
		return "internal_error"
	}
}

type PersonaStore interface {
	ReadPersonaDocument(persona.PersonaDocumentID) (persona.PersonaDocument, error)
	SavePersonaDocument(persona.PersonaDocumentID, string, string) (persona.PersonaDocument, error)
	ValidatePersonaDocument(persona.PersonaDocumentID, string) error
}
