package document

import (
	"bytes"
	"errors"
	"path"
	"strings"
)

const MaxInput = 32 << 20
const MaxOutput = 8 << 20

var ErrUnavailable = errors.New("document decoder is unavailable")
var ErrNotIncluded = errors.New("此版本不支持读取这类文档")

func Candidate(p string, data []byte) bool {
	switch strings.ToLower(path.Ext(p)) {
	case ".pdf", ".rtf", ".epub", ".doc", ".docx", ".docm", ".xls", ".xlsx", ".xlsm", ".xlsb",
		".ppt", ".pptx", ".pptm", ".pot", ".pps", ".ppsx", ".ppsm", ".odt", ".ods", ".odp":
		return true
	}
	head := bytes.TrimSpace(bytes.TrimPrefix(data, []byte{0xef, 0xbb, 0xbf}))
	return bytes.HasPrefix(head, []byte("%PDF-")) || bytes.HasPrefix(head, []byte(`{\rtf`)) ||
		bytes.HasPrefix(data, []byte{'P', 'K', 3, 4}) || bytes.HasPrefix(data, []byte{0xd0, 0xcf, 0x11, 0xe0, 0xa1, 0xb1, 0x1a, 0xe1})
}

type Error struct{ Code string }

func (e *Error) Error() string { return "document conversion failed: " + e.Code }
