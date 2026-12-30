package prompts

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"syscall"
	"unicode/utf8"

	"github.com/dearsprout/sprout/internal/features/prompts/blocks"
	promptdata "github.com/dearsprout/sprout/internal/features/prompts/contract"
)

const maxTemplate = 256 << 10
const maxBundle = 8 << 20

// Snapshot is immutable and instance-local. Its serialization is sufficient to
// resume without the override files or a process-global prompt configuration.
type Snapshot struct {
	values      map[string]string
	sources     map[string]string
	revision    string
	definitions json.RawMessage
}
type snapshotWire struct {
	Definitions json.RawMessage   `json:"definitions,omitempty"`
	Version     int               `json:"version"`
	Revision    string            `json:"revision"`
	Values      map[string]string `json:"values"`
	Sources     map[string]string `json:"sources"`
}

func sum(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }
func makeSnapshot(v, s map[string]string) Snapshot {
	raw, _ := json.Marshal(struct{ V, S map[string]string }{v, s})
	return Snapshot{values: v, sources: s, revision: sum(raw)}
}
func (s Snapshot) Revision() string { return s.revision }
func (s Snapshot) MarshalJSON() ([]byte, error) {
	return json.Marshal(snapshotWire{s.definitions, 1, s.revision, s.values, s.sources})
}
func Decode(raw []byte) (Snapshot, error) {
	s, _, err := Recover(raw, nil)
	return s, err
}

// Recover verifies the saved contents and definitions before filling gaps. Keep retired blocks:
// the pinned definitions can still refer to them. Only new built-in IDs can
// join a work snapshot, never unrelated extensions from a newer catalog.
func Recover(raw []byte, current func() Snapshot) (Snapshot, bool, error) {
	s, err := decodeSaved(raw)
	if err != nil {
		return Snapshot{}, false, err
	}
	defaults := Defaults()
	var live Snapshot
	changed := false
	for id, body := range defaults.values {
		if _, ok := s.values[id]; ok {
			continue
		}
		if !changed && current != nil {
			live = current()
		}
		changed = true
		if value, ok := live.values[id]; ok {
			s.values[id], s.sources[id] = value, live.sources[id]
		} else {
			s.values[id], s.sources[id] = body, defaults.sources[id]
		}
	}
	if changed {
		s = makeSnapshot(s.values, s.sources).Bind(s.definitions)
	}
	return s, changed, nil
}

func decodeSaved(raw []byte) (Snapshot, error) {
	var w snapshotWire
	if len(raw) > maxBundle || decodeJSON(raw, &w) != nil || w.Version != 1 {
		return Snapshot{}, errors.New("invalid prompt snapshot")
	}
	if len(w.Values) == 0 || len(w.Values) != len(w.Sources) {
		return Snapshot{}, errors.New("incomplete prompt snapshot")
	}
	for id, body := range w.Values {
		if !validID(id) || len(body) > maxTemplate || !utf8.ValidString(body) || strings.ContainsRune(body, 0) || strings.TrimSpace(body) == "" {
			return Snapshot{}, fmt.Errorf("invalid saved prompt: %s", id)
		}
		if w.Sources[id] != "builtin" && w.Sources[id] != "override" && w.Sources[id] != "instance" && w.Sources[id] != "workspace" {
			return Snapshot{}, fmt.Errorf("invalid saved prompt source: %s", id)
		}
	}
	s := makeSnapshot(w.Values, w.Sources).Bind(w.Definitions)
	if s.revision != w.Revision {
		return Snapshot{}, errors.New("prompt snapshot digest mismatch")
	}
	return s, nil
}

func WithSnapshot(ctx context.Context, s Snapshot) context.Context {
	return promptdata.WithLookup(ctx, func(id string) (string, bool) { v, ok := s.values[id]; return v, ok })
}

// CaptureIfAbsent preserves a work snapshot, or captures this instance's current
// bundle for standalone background checks.
func (c *Catalog) CaptureIfAbsent(ctx context.Context) (context.Context, error) {
	if promptdata.Captured(ctx) {
		return ctx, nil
	}
	snapshot, err := c.Reload()
	if err != nil {
		return ctx, err
	}
	return WithSnapshot(ctx, snapshot), nil
}

func Defaults() Snapshot {
	v, s := map[string]string{}, map[string]string{}
	err := fs.WalkDir(blocks.Files, ".", func(p string, d fs.DirEntry, e error) error {
		if e != nil {
			return e
		}
		if d.IsDir() || !strings.HasSuffix(p, ".md") {
			return nil
		}
		id := strings.TrimSuffix(p, ".md")
		data, err := blocks.Files.ReadFile(p)
		if err != nil {
			return err
		}
		v[id] = string(data)
		s[id] = "builtin"
		return nil
	})
	if err != nil {
		panic(err)
	}
	return makeSnapshot(v, s)
}

type File struct {
	ID         string `json:"id"`
	BaseSHA256 string `json:"baseSha256"`
	SHA256     string `json:"sha256"`
}
type Manifest struct {
	Version int    `json:"version"`
	Files   []File `json:"files"`
}
type Info struct {
	ID     string `json:"id"`
	SHA256 string `json:"sha256"`
	Source string `json:"source"`
}

func (s Snapshot) List() []Info {
	v := []Info{}
	for id, body := range s.values {
		v = append(v, Info{id, sum([]byte(body)), s.sources[id]})
	}
	sort.Slice(v, func(i, j int) bool { return v[i].ID < v[j].ID })
	return v
}
func validID(id string) bool {
	return id != "" && fs.ValidPath(id) && id != "." && path.Clean(id) == id && !strings.ContainsAny(id, "\\\x00") && !strings.HasSuffix(id, ".md")
}

var placeholders = regexp.MustCompile(`\{\{?[A-Za-z_][A-Za-z0-9_]*\}\}?`)

func validate(id, body, base string) error {
	if len(body) > maxTemplate || !utf8.ValidString(body) || strings.ContainsRune(body, 0) || strings.TrimSpace(body) == "" {
		return fmt.Errorf("invalid prompt body: %s", id)
	}
	expected, actual := placeholders.FindAllString(base, -1), placeholders.FindAllString(body, -1)
	// A formatting template must retain every consuming directive in order.
	// Literal %% consumes no argument; counting "%q" substrings would accept
	// "%%q" and silently corrupt the rendered model input.
	if strings.Contains(base, "%") {
		want, err := formatDirectives(base)
		if err != nil {
			return fmt.Errorf("invalid builtin format %s: %w", id, err)
		}
		got, err := formatDirectives(body)
		if err != nil || strings.Join(want, "\x00") != strings.Join(got, "\x00") {
			return fmt.Errorf("prompt %s changed printf placeholders", id)
		}
	}

	sort.Strings(expected)
	sort.Strings(actual)
	if strings.Join(expected, "\x00") != strings.Join(actual, "\x00") {
		return fmt.Errorf("prompt %s changed required placeholders", id)
	}
	return nil
}

// formatDirectives tokenizes fmt's flags, argument indexes, width, precision
// and verb. We preserve the exact original consuming directives rather than
// guessing whether a new verb/index consumes the same argument types.
func formatDirectives(text string) ([]string, error) {
	directives := []string{}
	for i := 0; i < len(text); i++ {
		if text[i] != '%' {
			continue
		}
		start := i
		i++
		if i < len(text) && text[i] == '%' {
			continue
		}
		for i < len(text) && strings.ContainsRune("+-# 0123456789[].*", rune(text[i])) {
			i++
		}
		if i >= len(text) {
			return nil, errors.New("incomplete printf directive")
		}
		// Unknown verbs are retained and rejected by exact signature comparison.
		_, size := utf8.DecodeRuneInString(text[i:])
		i += size - 1
		directives = append(directives, text[start:i+1])
	}
	return directives, nil
}

// Catalog checks a manifest as one bundle. A caller may keep the returned last
// good snapshot on an error, but must report the error rather than hiding it.
type Catalog struct {
	dir       string
	mu        sync.Mutex
	current   Snapshot
	published func() Snapshot
}

func Open(dir string) (*Catalog, error) {
	if !filepath.IsAbs(dir) {
		return nil, errors.New("prompt override directory must be absolute")
	}
	c := &Catalog{dir: dir, current: Defaults()}
	_, err := c.Reload()
	return c, err
}

// ReadCandidate parses the manifest without publishing a partial generation.
func (c *Catalog) ReadCandidate() (Snapshot, error) { return load(c.dir) }

// Follow binds standalone consumers to the same atomic snapshot as admission.
func (c *Catalog) Follow(current func() Snapshot) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.published = current
}

func (c *Catalog) Reload() (Snapshot, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.published != nil {
		return c.published(), nil
	}
	next, err := c.ReadCandidate()
	if err != nil {
		return c.current, err
	}
	c.current = next
	return next, nil
}
func read(root *os.Root, name string, limit int64) ([]byte, error) {
	// OpenRoot enforces containment even if path components change concurrently.
	parts := strings.Split(name, "/")
	for i := range parts {
		info, e := root.Lstat(strings.Join(parts[:i+1], "/"))
		if e != nil {
			return nil, e
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return nil, errors.New("prompt symlinks are not supported")
		}
		if i == len(parts)-1 && !info.Mode().IsRegular() {
			return nil, errors.New("prompt must be a regular file")
		}
	}
	// Do not block if a file is replaced with a FIFO after Lstat. Regular files
	// ignore O_NONBLOCK on the supported Darwin/Linux server platforms.
	f, e := root.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if e != nil {
		return nil, e
	}
	defer f.Close()
	info, e := f.Stat()
	if e != nil {
		return nil, e
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("prompt must be a regular file")
	}
	b, e := io.ReadAll(io.LimitReader(f, limit+1))
	if int64(len(b)) > limit {
		return nil, errors.New("prompt file exceeds limit")
	}
	return b, e
}

// activation is a single atomic file containing only explicit overrides. The
// full defaults are captured later, per work item, rather than exported at boot.
type override struct {
	Body       string `json:"body"`
	BaseSHA256 string `json:"baseSha256"`
	SHA256     string `json:"sha256"`
}
type activation struct {
	Version int                 `json:"version"`
	Files   map[string]override `json:"files"`
}

func load(dir string) (Snapshot, error) {
	base := Defaults()
	root, err := os.OpenRoot(dir)
	if errors.Is(err, os.ErrNotExist) {
		return base, nil
	}
	if err != nil {
		return Snapshot{}, err
	}
	defer root.Close()
	raw, err := read(root, "active.json", maxBundle)
	if errors.Is(err, os.ErrNotExist) {
		return base, nil
	}
	if err != nil {
		return Snapshot{}, err
	}
	var a activation
	if err = decodeJSON(raw, &a); err != nil {
		return Snapshot{}, err
	}
	if a.Version != 1 {
		return Snapshot{}, errors.New("unsupported active prompt version")
	}
	for id, entry := range a.Files {
		builtin, ok := base.values[id]
		if !validID(id) || !ok {
			return Snapshot{}, fmt.Errorf("unknown prompt id: %s", id)
		}
		if entry.BaseSHA256 != sum([]byte(builtin)) {
			return Snapshot{}, fmt.Errorf("default prompt changed; review override: %s", id)
		}
		if entry.SHA256 != sum([]byte(entry.Body)) {
			return Snapshot{}, fmt.Errorf("active prompt digest mismatch: %s", id)
		}
		if err = validate(id, entry.Body, builtin); err != nil {
			return Snapshot{}, err
		}
		base.values[id] = entry.Body
		base.sources[id] = "override"
	}
	return makeSnapshot(base.values, base.sources), nil
}
func decodeJSON(raw []byte, v any) error {
	d := json.NewDecoder(strings.NewReader(string(raw)))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		return err
	}
	if d.Decode(new(any)) != io.EOF {
		return errors.New("trailing JSON content")
	}
	return nil
}
