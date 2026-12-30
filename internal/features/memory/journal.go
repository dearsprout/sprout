package memory

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/dearsprout/sprout/internal/capabilities/sandbox/persona"
	memorydata "github.com/dearsprout/sprout/internal/features/memory/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

const journalLimit = 4 << 20

func dailyFile(name string) bool {
	if !strings.HasSuffix(name, ".md") {
		return false
	}
	_, err := time.Parse(time.DateOnly, strings.TrimSuffix(name, ".md"))
	return err == nil
}

func (d *Files) journalDir(create bool) (*os.Root, error) {
	home, err := os.OpenRoot(d.persona.AssistantHome())
	if err != nil {
		return nil, err
	}
	defer home.Close()
	if create {
		if err := home.Mkdir("memory", 0700); err != nil && !errors.Is(err, fs.ErrExist) {
			return nil, err
		}
	}
	info, err := home.Lstat("memory")
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fs.ErrPermission
	}
	return home.OpenRoot("memory")
}

// Only a calendar date can address a journal. Never traverse a link or
// append through another name for a private file.
func journalFile(dir *os.Root, name string, appendText string) (string, error) {
	if !dailyFile(name) {
		return "", recorderr.ErrNotFound
	}
	flags := os.O_RDONLY
	if appendText != "" {
		flags = os.O_RDWR | os.O_CREATE | os.O_APPEND
	}
	f, err := dir.OpenFile(name, flags|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0600)
	if err != nil {
		return "", err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", fs.ErrPermission
	}
	if stat, ok := info.Sys().(*syscall.Stat_t); ok && stat.Nlink > 1 {
		return "", fs.ErrPermission
	}
	data, err := io.ReadAll(io.LimitReader(f, journalLimit+1))
	if err != nil {
		return "", err
	}
	if len(data) > journalLimit || !utf8.Valid(data) {
		return "", recorderr.ErrInvalid
	}
	raw := string(data)
	if appendText != "" {
		// Retry after a crash between the append and the cursor commit.
		var add strings.Builder
		if len(data) > 0 && data[len(data)-1] != '\n' {
			add.WriteByte('\n')
		}
		existing := map[string]bool{}
		for line := range strings.SplitSeq(raw, "\n") {
			existing[line] = true
		}
		for line := range strings.SplitSeq(appendText, "\n") {
			if line != "" && !existing[line] {
				add.WriteString(line + "\n")
				existing[line] = true
			}
		}
		if len(data)+add.Len() > journalLimit {
			return "", recorderr.ErrInvalid
		}
		if add.Len() > 0 {
			if _, err = f.WriteString(add.String()); err != nil {
				return "", err
			}
			if err = f.Sync(); err != nil {
				return "", err
			}
		}
	}
	return raw, nil
}

func (d *Files) memoryHit(path string, line int, text string) memorydata.MemoryHit {
	return memorydata.MemoryHit{ID: fmt.Sprintf("file:%s:%d", path, line), Path: filepath.Join(d.persona.AssistantHome(), path), Line: line, Text: text}
}

// The search index includes working conventions, but maintenance only
// reconciles the two user-memory documents.
func searchableDocuments() []persona.PersonaDocumentID {
	return []persona.PersonaDocumentID{persona.UserDocument, persona.MemoryDocument, persona.AgentsDocument}
}

func (d *Files) MemoryLine(id string) (memorydata.MemoryHit, error) {
	fields := strings.Split(id, ":")
	if len(fields) != 3 || fields[0] != "file" {
		return memorydata.MemoryHit{}, recorderr.ErrNotFound
	}
	line, err := strconv.Atoi(fields[2])
	if err != nil || line < 1 {
		return memorydata.MemoryHit{}, recorderr.ErrNotFound
	}
	path := fields[1]
	var raw string
	ids := searchableDocuments()
	if i := slices.IndexFunc(ids, func(id persona.PersonaDocumentID) bool { return path == id.Filename() }); i >= 0 {
		doc, err := d.persona.ReadPersonaDocument(ids[i])
		if err != nil {
			return memorydata.MemoryHit{}, err
		}
		raw = doc.Markdown
	} else {
		name, ok := strings.CutPrefix(path, "memory/")
		if !ok || !dailyFile(name) {
			return memorydata.MemoryHit{}, recorderr.ErrNotFound
		}
		dir, err := d.journalDir(false)
		if err != nil {
			return memorydata.MemoryHit{}, err
		}
		defer dir.Close()
		raw, err = journalFile(dir, name, "")
		if err != nil {
			return memorydata.MemoryHit{}, err
		}
	}
	lines := strings.Split(raw, "\n")
	if line > len(lines) {
		return memorydata.MemoryHit{}, recorderr.ErrNotFound
	}
	return d.memoryHit(path, line, lines[line-1]), nil
}

func (d *Files) SearchMemory(ctx context.Context, query string) ([]memorydata.MemoryHit, error) {
	var hits []memorydata.MemoryHit
	q := strings.ToLower(query)
	scan := func(path, raw string, limit int) {
		lines := strings.Split(raw, "\n")
		for i, text := range slices.Backward(lines) {
			if len(hits) >= limit {
				return
			}
			if strings.Contains(strings.ToLower(text), q) {
				excerpt := []rune(text)
				hits = append(hits, d.memoryHit(path, i+1, string(excerpt[:min(1000, len(excerpt))])))
			}
		}
	}
	for _, id := range searchableDocuments() {
		doc, err := d.persona.ReadPersonaDocument(id)
		if err != nil {
			return nil, err
		}
		scan(doc.Filename, doc.Markdown, len(hits)+5)
	}
	dir, err := d.journalDir(false)
	if errors.Is(err, fs.ErrNotExist) {
		return hits, nil
	}
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	entries, err := fs.ReadDir(dir.FS(), ".")
	if err != nil {
		return nil, err
	}
	for _, e := range slices.Backward(entries) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if len(hits) >= 20 {
			break
		}
		if !dailyFile(e.Name()) || !e.Type().IsRegular() {
			continue
		}
		raw, err := journalFile(dir, e.Name(), "")
		if err != nil {
			return nil, err
		}
		scan("memory/"+e.Name(), raw, 20)
	}
	return hits, nil
}
