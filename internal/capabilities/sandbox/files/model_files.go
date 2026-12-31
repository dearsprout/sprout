package files

import (
	"bytes"
	"errors"
	"fmt"
	"path"
	"strings"
	"unicode/utf8"
)

var (
	ErrReadRequired   = errors.New("read the current file before overwriting its existing contents")
	ErrTextNotFound   = errors.New("old_text was not found in the file")
	ErrOutcomeUnknown = errors.New("the earlier file action was interrupted; inspect the file before retrying")
)

// ModelFileRequest binds a write to the caller and durable tool-call identity.
// IDs are supplied by the runtime, never accepted as model arguments.
type ModelFileRequest struct {
	StartLine   int64  `json:"start_line,omitempty"`
	EndLine     int64  `json:"end_line,omitempty"`
	ReplaceAll  bool   `json:"replace_all,omitempty"`
	SessionID   string `json:"session_id"`
	OperationID string `json:"operation_id"`
	Path        string `json:"path"`
	Mode        string `json:"mode,omitempty"`
	Content     string `json:"content,omitempty"`
	OldText     string `json:"old_text,omitempty"`
	NewText     string `json:"new_text,omitempty"`
}

// Paths is the per-instance path context shared by file tools and the command host.
type Paths struct {
	AssistantHome string
	UserHome      string
}

type PathError struct{ Home string }

func (e *PathError) Error() string {
	return "文件工具只能访问助理主目录 " + e.Home + " 内的文件和目录。"
}
func (e *PathError) Unwrap() error { return ErrForbidden }

// HomeRelative resolves file paths and command workdirs before applying
// file-tool visibility rules. The caller checks symlinks on the filesystem.
func (r Paths) HomeRelative(p string) (string, error) {
	denied := &PathError{r.AssistantHome}
	if !path.IsAbs(r.AssistantHome) || r.AssistantHome == "/" || len(p) > 4096 || !utf8.ValidString(p) || strings.ContainsAny(p, "\\\x00\r\n\t") {
		return "", denied
	}
	for part := range strings.SplitSeq(p, "/") {
		if part == ".." {
			return "", denied
		}
	}
	if p == "~" || strings.HasPrefix(p, "~/") {
		if !path.IsAbs(r.UserHome) {
			return "", denied
		}
		p = path.Join(r.UserHome, p[1:])
	}
	if path.IsAbs(p) {
		p = path.Clean(p)
		if p == r.AssistantHome {
			return ".", nil
		}
		var ok bool
		p, ok = strings.CutPrefix(p, r.AssistantHome+"/")
		if !ok {
			return "", denied
		}
	}
	p = path.Clean(p)
	if strings.HasPrefix(p, "~") || len(p) > 1024 || strings.ContainsRune(p, ':') {
		return "", denied
	}
	return p, nil
}

// ModelPath also enforces the file API's reserved names and directories.
func (r Paths) ModelPath(p string) (string, error) {
	relative, err := r.HomeRelative(p)
	if err != nil {
		return "", err
	}
	name, err := Normalize(relative)
	if err != nil {
		return "", &PathError{r.AssistantHome}
	}
	return name, nil
}

// UTF-8 validity alone does not make a document plain text: PDF and RTF may
// contain only ASCII. Until their real readers are connected, do not expose
// their source bytes as a successful document read (or grant an overwrite).
func ModelPlainText(p string, data []byte) bool {
	switch strings.ToLower(path.Ext(p)) {
	case ".pdf", ".rtf", ".epub", ".doc", ".docx", ".docm", ".dot", ".dotx", ".dotm",
		".xls", ".xlsx", ".xlsm", ".xlsb", ".xlt", ".xltx", ".xltm",
		".ppt", ".pptx", ".pptm", ".pot", ".potx", ".potm", ".pps", ".ppsx", ".ppsm",
		".odt", ".ods", ".odp", ".odg", ".odf", ".ott", ".ots", ".otp",
		".png", ".jpg", ".jpeg", ".gif", ".webp":
		return false
	}
	head := bytes.TrimSpace(bytes.TrimPrefix(data, []byte{0xef, 0xbb, 0xbf}))
	if bytes.HasPrefix(head, []byte("%PDF-")) || bytes.HasPrefix(head, []byte(`{\rtf`)) ||
		bytes.HasPrefix(data, []byte("GIF87a")) || bytes.HasPrefix(data, []byte("GIF89a")) {
		return false
	}
	return utf8.Valid(data) && bytes.IndexByte(data, 0) < 0
}

// MaxModelWriteBytes bounds one decoded write, before the file size check.
const MaxModelWriteBytes = 128 << 10

// ModelLines applies the workspace reader's pagination to stored text.
func ModelLines(data []byte, offset, limit int64) (string, error) {
	if offset < 1 || limit < 1 || limit > 10000 {
		return "", ErrInvalid
	}
	return Paginate(data, offset, limit)
}

func Paginate(data []byte, offset, limit int64) (string, error) {
	const maxOutput = 64 << 10
	lines := bytes.SplitAfter(data, []byte{'\n'})
	if len(lines) > 0 && len(lines[len(lines)-1]) == 0 {
		lines = lines[:len(lines)-1]
	}
	var out strings.Builder
	start := offset - 1
	if start > int64(len(lines)) {
		return "", ErrInvalid
	}
	end := start
	for end < int64(len(lines)) && end-start < limit {
		line := lines[end]
		continuationBytes := 0
		if end+1 < int64(len(lines)) {
			continuationBytes = len(ModelContinuation(end + 2))
		}
		if out.Len()+len(line)+continuationBytes > maxOutput {
			if out.Len() == 0 {
				return "", ErrTooLarge
			}
			break
		}
		out.Write(line)
		end++
	}
	if end < int64(len(lines)) {
		out.WriteString(ModelContinuation(end + 1))
	}
	return out.String(), nil
}

func ModelContinuation(offset int64) string {
	return fmt.Sprintf("\n[More lines available. Continue with offset=%d.]", offset)
}
