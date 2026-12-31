package files

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"strings"
)

type Document struct {
	Original, Text                   string
	Exists, Observed, Deleted, Dirty bool
}
type BatchStore interface {
	SnapshotText(context.Context, string, string) (Document, error)
	CommitText(context.Context, ModelFileRequest, map[string]*Document, string) error
}
type Batch struct {
	Service Service
	Request ModelFileRequest
	Allow   func(path, operation string) bool
	// Scoped callers can resolve aliases and expose read-only virtual documents.
	Resolve   func(string) (string, error)
	ReadExtra func(context.Context, string) (string, error)
	Docs      map[string]*Document
	Trace     []string
	size      int
	missing   []string
}

func (b *Batch) document(ctx context.Context, p, op string) (*Document, error) {
	if b.Resolve != nil {
		var err error
		p, err = b.Resolve(p)
		if err != nil {
			return nil, err
		}
	}
	name, err := b.Service.Paths().ModelPath(p)
	if err != nil || name != p || MemoryPath(name) || PersonaID(name) != "" || Immutable(name) {
		return nil, ErrForbidden
	}
	if len(b.Trace) >= 64 {
		return nil, errors.New("too many file operations")
	}
	b.Trace = append(b.Trace, op+" "+name)
	if !b.Allow(name, op) {
		if op != "read" || b.ReadExtra == nil {
			return nil, ErrForbidden
		}
		text, err := b.ReadExtra(ctx, name)
		if err != nil {
			return nil, err
		}
		b.size += len(text)
		if b.size > 2<<20 {
			return nil, ErrTooLarge
		}
		return &Document{Text: text, Exists: true}, nil
	}
	d := b.Docs[name]
	if d == nil {
		if b.Docs == nil {
			b.Docs = map[string]*Document{}
		}
		store, ok := b.Service.(BatchStore)
		if !ok {
			return nil, ErrUnsupported
		}
		v, err := store.SnapshotText(ctx, b.Request.SessionID, name)
		if err != nil {
			return nil, err
		}
		b.size += len(v.Text)
		if b.size > 2<<20 {
			return nil, ErrTooLarge
		}
		d = &v
		b.Docs[name] = d
	}
	if op == "read" && (d.Exists || d.Dirty) {
		d.Observed = true
	}
	if op != "read" && d.Exists && !d.Observed {
		return nil, fmt.Errorf("%s: %w", p, ErrReadRequired)
	}
	if d.Deleted {
		return nil, ErrConflict
	}
	return d, nil
}
func (b *Batch) Patch(ctx context.Context, patch string) error {
	lines := strings.Split(strings.TrimSuffix(strings.ReplaceAll(patch, "\r\n", "\n"), "\n"), "\n")
	if len(lines) < 3 || lines[0] != "*** Begin Patch" || lines[len(lines)-1] != "*** End Patch" {
		return errors.New("expected *** Begin Patch and *** End Patch")
	}
	lines = lines[1 : len(lines)-1]
	for len(lines) > 0 {
		header, p, ok := strings.Cut(lines[0], ": ")
		if !ok || p == "" {
			return ErrInvalid
		}
		lines = lines[1:]
		op := map[string]string{"*** Add File": "add", "*** Update File": "edit", "*** Delete File": "delete"}[header]
		if op == "" {
			return ErrInvalid
		}
		d, err := b.document(ctx, p, op)
		if err != nil {
			return err
		}
		if op == "add" {
			if d.Exists || d.Dirty {
				return fs.ErrExist
			}
			var body strings.Builder
			for len(lines) > 0 && strings.HasPrefix(lines[0], "+") {
				body.WriteString(lines[0][1:] + "\n")
				lines = lines[1:]
			}
			d.Text = body.String()
			d.Dirty = true
			continue
		}
		if !d.Exists && !d.Dirty {
			return fs.ErrNotExist
		}
		if op == "delete" && !d.Exists {
			return ErrConflict
		}
		if op == "delete" {
			d.Deleted = true
			d.Dirty = true
			continue
		}
		move := ""
		if len(lines) > 0 && strings.HasPrefix(lines[0], "*** Move to: ") {
			move = strings.TrimPrefix(lines[0], "*** Move to: ")
			lines = lines[1:]
		}
		count := 0
		for len(lines) > 0 && strings.HasPrefix(lines[0], "@@") {
			count++
			if lines[0] != "@@" {
				return fmt.Errorf("%s hunk %d: use a bare @@ and include context lines", p, count)
			}
			if count > 128 || len(d.Text) > 1<<20 {
				return ErrTooLarge
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			lines = lines[1:]
			var old, next strings.Builder
			for len(lines) > 0 && len(lines[0]) > 0 && strings.ContainsAny(lines[0][:1], "+- ") {
				l := lines[0]
				lines = lines[1:]
				if l[0] != '+' {
					old.WriteString(l[1:] + "\n")
				}
				if l[0] != '-' {
					next.WriteString(l[1:] + "\n")
				}
			}
			if old.Len() == 0 {
				return fmt.Errorf("%s hunk %d: include context", p, count)
			}
			eof := len(lines) > 0 && lines[0] == "*** End of File"
			if eof {
				lines = lines[1:]
			}
			crlf := strings.Contains(d.Text, "\r\n") && !strings.Contains(strings.ReplaceAll(d.Text, "\r\n", ""), "\n")
			source := "\n" + d.Text
			if crlf {
				source = strings.ReplaceAll(source, "\r\n", "\n")
			}
			noLF := !strings.HasSuffix(source, "\n")
			if noLF {
				source += "\n"
			}
			if eof && !strings.HasSuffix(source, "\n"+old.String()) {
				return ErrTextNotFound
			}
			out, _, err := ReplaceText([]byte(source), ModelFileRequest{OldText: "\n" + old.String(), NewText: "\n" + next.String()})
			if err != nil {
				return fmt.Errorf("%s hunk %d: %w", p, count, err)
			}
			d.Text = string(out[1:])
			if noLF {
				d.Text = strings.TrimSuffix(d.Text, "\n")
			}
			if crlf {
				d.Text = strings.ReplaceAll(d.Text, "\n", "\r\n")
			}
			d.Dirty = true
		}
		if move != "" {
			if !b.Allow(p, "delete") {
				return ErrForbidden
			}
			target, err := b.document(ctx, move, "add")
			if err != nil {
				return err
			}
			if target.Exists || target.Dirty {
				return ErrConflict
			}
			target.Text = d.Text
			target.Dirty = true
			d.Deleted = true
			d.Dirty = true
		} else if count == 0 {
			return ErrInvalid
		}
	}
	return nil
}
