package files

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	workspacefs "github.com/dearsprout/sprout/internal/capabilities/sandbox/files"
	"github.com/google/uuid"
	"io"
	"io/fs"
	"os"
	"path"
	"sort"
	"strings"
	"syscall"
	"unicode/utf8"
)

type modelReadReceipt struct {
	Version string `json:"version"`
}

type modelFileReceipt struct {
	Signature string `json:"signature"`
	Status    string `json:"status"`
	Result    string `json:"result"`
}

func modelReadKey(session, p string) string {
	return "model-read-" + digest([]byte(session+"\x00"+p)) + ".json"
}

func modelOperationKey(session, id string) string {
	return "model-op-" + digest([]byte(session+"\x00"+id)) + ".json"
}

func (s *Service) loadModelRecord(key string, into any) error {
	f, err := s.private.OpenFile(key, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err = safeRegular(f); err != nil {
		return err
	}
	return json.NewDecoder(io.LimitReader(f, 128<<10)).Decode(into)
}

func (s *Service) saveModelRecord(key string, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return saveModelBytes(s.private, key, data)
}

func saveModelBytes(dir *os.Root, key string, data []byte) error {
	tmp := "model-tmp-" + uuid.NewString()
	f, err := dir.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer dir.Remove(tmp)
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	err = errors.Join(err, f.Close())
	if err != nil {
		return err
	}
	return dir.Rename(tmp, key)
}

// modelDocumentLocked takes a complete, bounded snapshot. Version includes the
// persona revision when applicable, so a settings edit invalidates a model read.
func (s *Service) modelDocumentLocked(p string) ([]byte, string, error) {
	if _, err := s.validate(p, false); err != nil {
		return nil, "", err
	}
	if id := workspacefs.PersonaID(p); id != "" {
		if s.persona == nil {
			return nil, "", fs.ErrNotExist
		}
		d, err := s.persona.ReadPersonaDocument(id)
		if err != nil {
			return nil, "", err
		}
		if !d.Exists {
			return nil, d.Version, fs.ErrNotExist
		}
		return []byte(d.Markdown), d.Version, nil
	}
	f, err := s.root.OpenFile(p, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, "", err
	}
	defer f.Close()
	info, err := safeRegular(f)
	if err != nil {
		return nil, "", err
	}
	if info.Size() > workspacefs.MaxFileBytes {
		return nil, "", workspacefs.ErrTooLarge
	}
	data, err := io.ReadAll(io.LimitReader(f, workspacefs.MaxFileBytes+1))
	if err != nil {
		return nil, "", err
	}
	if len(data) > workspacefs.MaxFileBytes {
		return nil, "", workspacefs.ErrTooLarge
	}
	return data, digest(data), nil
}

// ReadForModel reads text by line. The HTTP API reads by byte.
// Nontext formats require a decoder.
func (s *Service) ReadForModel(ctx context.Context, session, p string, offset, limit int64) (string, error) {
	if session == "" || offset < 1 || limit < 1 || limit > 10000 {
		return "", workspacefs.ErrInvalid
	}
	p, err := s.paths.ModelPath(p)
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err = ctx.Err(); err != nil {
		return "", err
	}
	info, err := s.statLocked(p)
	if err != nil {
		return "", err
	}
	if info.Kind == "directory" {
		return s.modelDirectoryLocked(ctx, p)
	}
	data, version, err := s.modelDocumentLocked(p)
	if err != nil {
		return "", err
	}
	if !workspacefs.ModelPlainText(p, data) {
		return "", workspacefs.ErrUnsupported
	}
	return s.modelTextLocked(session, p, data, version, offset, limit)
}

func (s *Service) modelTextLocked(session, p string, data []byte, version string, offset, limit int64) (string, error) {
	text, err := workspacefs.Paginate(data, offset, limit)
	// A compact icon draft can be one line as large as a single write.
	if errors.Is(err, workspacefs.ErrTooLarge) && offset == 1 && len(data) <= workspacefs.MaxModelWriteBytes {
		if draft, _ := path.Match("workspace/skins/*/icons.json", p); draft && !bytes.Contains(bytes.TrimSuffix(data, []byte{'\n'}), []byte{'\n'}) {
			text, err = string(data), nil
		}
	}
	if err != nil {
		return "", err
	}
	// A request just beyond EOF did not reveal any of a nonempty file.
	if len(data) > 0 && text == "" {
		return text, nil
	}
	if err = s.saveModelRecord(modelReadKey(session, p), modelReadReceipt{Version: version}); err != nil {
		return "", err
	}
	return text, nil
}

func (s *Service) modelDirectoryLocked(ctx context.Context, p string) (string, error) {
	var rows []string
	var visit func(string, int) error
	visit = func(dir string, depth int) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		f, err := s.openDir(dir)
		if err != nil {
			return err
		}
		names, err := f.Readdirnames(workspacefs.MaxEntries + 1)
		f.Close()
		if err != nil && err != io.EOF {
			return err
		}
		if len(names) > workspacefs.MaxEntries {
			return workspacefs.ErrTooLarge
		}
		sort.Strings(names)
		for _, name := range names {
			if strings.HasPrefix(name, ".") {
				continue
			}
			child := path.Join(dir, name)
			entry, err := s.statLocked(child)
			if errors.Is(err, workspacefs.ErrForbidden) || errors.Is(err, fs.ErrNotExist) {
				continue
			}
			if err != nil {
				return err
			}
			label := path.Join(s.paths.AssistantHome, child)
			if entry.Kind == "directory" {
				label += "/"
			}
			rows = append(rows, label)
			if len(rows) > 1000 {
				return workspacefs.ErrTooLarge
			}
			if depth < 2 && entry.Kind == "directory" {
				if err = visit(child, depth+1); err != nil {
					return err
				}
			}
		}
		return nil
	}
	if err := visit(p, 1); err != nil {
		return "", err
	}
	sort.Strings(rows)
	result := strings.Join(rows, "\n")
	if len(result) > 64<<10 {
		return "", workspacefs.ErrTooLarge
	}
	return result, nil
}

func (s *Service) ModelFileReceipt(q workspacefs.ModelFileRequest) (string, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, err := s.paths.ModelPath(q.Path)
	if err != nil {
		return "", false, err
	}
	q.Path = p
	return s.modelFileReceiptLocked(q)
}

func (s *Service) modelFileReceiptLocked(q workspacefs.ModelFileRequest) (string, bool, error) {
	if q.SessionID == "" || q.OperationID == "" {
		return "", false, workspacefs.ErrInvalid
	}
	body, _ := json.Marshal(q)
	var receipt modelFileReceipt
	err := s.loadModelRecord(modelOperationKey(q.SessionID, q.OperationID), &receipt)
	if errors.Is(err, fs.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	if receipt.Signature != digest(body) {
		return "", false, workspacefs.ErrConflict
	}
	if receipt.Status != "completed" {
		return "", false, workspacefs.ErrOutcomeUnknown
	}
	return receipt.Result, true, nil
}

// ModifyForModel serializes model changes with the public file API. The durable
// intent precedes the mutation. An interrupted intent is never blindly retried;
// a committed receipt is replayed even if the file was later moved or deleted.
func (s *Service) ModifyForModel(ctx context.Context, q workspacefs.ModelFileRequest) (string, error) {
	if q.SessionID == "" || q.OperationID == "" || !utf8.ValidString(q.Content) || !utf8.ValidString(q.OldText) || !utf8.ValidString(q.NewText) {
		return "", workspacefs.ErrInvalid
	}
	if q.Mode != "overwrite" && q.Mode != "append" && q.Mode != "edit" {
		return "", workspacefs.ErrInvalid
	}
	if q.Mode == "edit" && q.OldText == "" {
		return "", workspacefs.ErrInvalid
	}
	p, err := s.paths.ModelPath(q.Path)
	if err != nil {
		return "", err
	}
	q.Path = p
	s.mu.Lock()
	defer s.mu.Unlock()
	if err = ctx.Err(); err != nil {
		return "", err
	}
	if result, found, err := s.modelFileReceiptLocked(q); err != nil || found {
		return result, err
	}
	if _, err = s.validate(p, true); err != nil {
		return "", err
	}
	old, version, err := s.modelDocumentLocked(p)
	exists := err == nil
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	var seen modelReadReceipt
	seenErr := s.loadModelRecord(modelReadKey(q.SessionID, p), &seen)
	if seenErr != nil && !errors.Is(seenErr, fs.ErrNotExist) {
		return "", seenErr
	}
	if q.Mode == "overwrite" && len(old) > 0 && (seenErr != nil || seen.Version != version) {
		return "", workspacefs.ErrReadRequired
	}
	data := []byte(q.Content)
	result := ""
	switch q.Mode {
	case "append":
		data = append(bytes.Clone(old), data...)
	case "edit":
		if !exists {
			return "", fs.ErrNotExist
		}
		if !workspacefs.ModelPlainText(p, old) {
			return "", workspacefs.ErrUnsupported
		}
		index := bytes.Index(old, []byte(q.OldText))
		if index < 0 {
			return "", workspacefs.ErrTextNotFound
		}
		data = []byte(strings.Replace(string(old), q.OldText, q.NewText, 1))
		result = fmt.Sprintf("Replaced the first exact match in %s.", path.Join(s.paths.AssistantHome, p))
		remaining := []int{}
		for start := index + len(q.OldText); start < len(old); {
			i := bytes.Index(old[start:], []byte(q.OldText))
			if i < 0 {
				break
			}
			i += start
			if len(remaining) < 100 {
				remaining = append(remaining, bytes.Count(old[:i], []byte{'\n'})+1)
			}
			start = i + len(q.OldText)
		}
		if len(remaining) > 0 {
			result += fmt.Sprintf(" Other matches in the original file at lines %v (up to 100 shown).", remaining)
		}
	}
	if len(data) > workspacefs.MaxFileBytes {
		return "", workspacefs.ErrTooLarge
	}
	if id := workspacefs.PersonaID(p); id != "" {
		if s.persona == nil {
			return "", fs.ErrNotExist
		}
		if err := s.persona.ValidatePersonaDocument(id, string(data)); err != nil {
			return "", err
		}
	}
	if result == "" {
		result = fmt.Sprintf("Wrote %d bytes to %s (%s).", len(q.Content), path.Join(s.paths.AssistantHome, p), q.Mode)
	}
	body, _ := json.Marshal(q)
	receipt := modelFileReceipt{Signature: digest(body), Status: "pending", Result: result}
	key := modelOperationKey(q.SessionID, q.OperationID)
	if err = s.saveModelRecord(key, receipt); err != nil {
		return "", err
	}
	if id := workspacefs.PersonaID(p); id != "" {
		if s.persona == nil {
			return "", workspacefs.ErrOutcomeUnknown
		}
		if _, err = s.persona.SavePersonaDocument(id, string(data), version); err != nil {
			return "", errors.Join(workspacefs.ErrOutcomeUnknown, err)
		}
	} else if err = s.writeLocked(p, data, exists, false, true); err != nil {
		return "", errors.Join(workspacefs.ErrOutcomeUnknown, err)
	}
	s.changedLocked(p, "modified")
	// Updating an already-observed file does not revoke the same conversation's
	// read; creating or appending without reading does not manufacture one.
	if seenErr == nil && seen.Version == version {
		_, nextVersion, e := s.modelDocumentLocked(p)
		if e != nil {
			return "", errors.Join(workspacefs.ErrOutcomeUnknown, e)
		}
		if e = s.saveModelRecord(modelReadKey(q.SessionID, p), modelReadReceipt{Version: nextVersion}); e != nil {
			return "", errors.Join(workspacefs.ErrOutcomeUnknown, e)
		}
	}
	receipt.Status = "completed"
	if err = s.saveModelRecord(key, receipt); err != nil {
		return "", errors.Join(workspacefs.ErrOutcomeUnknown, err)
	}
	return result, nil
}
