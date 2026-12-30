package mail

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/dearsprout/sprout/internal/adapters/connector/internal/auth"
	cc "github.com/dearsprout/sprout/internal/capabilities/connector"
	workspacefs "github.com/dearsprout/sprout/internal/capabilities/sandbox/files"
)

type Files interface {
	Paths() workspacefs.Paths
	OpenFile(string) (workspacefs.File, workspacefs.Entry, error)
	Read(workspacefs.ReadRequest) (workspacefs.ReadResult, error)
	CreateExclusive(string, []byte) error
}

func cleanMailName(s string) string {
	name := path.Base(strings.ReplaceAll(s, "\\", "/"))
	name = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || unicode.Is(unicode.Zl, r) || unicode.Is(unicode.Zp, r) || strings.ContainsRune(`<>:"/\|?*`, r) {
			return '_'
		}
		return r
	}, name)
	name = strings.Trim(name, " .")
	if name == "" || name == "_" || strings.HasPrefix(name, "~") {
		return "附件"
	}
	if len(name) > 200 {
		ext := path.Ext(name)
		if len(ext) > 30 {
			ext = ""
		}
		name = name[:200-len(ext)]
		for !utf8.ValidString(name) {
			name = name[:len(name)-1]
		}
		name += ext
	}
	return name
}

var oversizedAttachment = mailInvalid("单个附件最多 25 MiB，请在邮箱中下载")

func (a *mailAttachment) read(r io.Reader, secret string) error {
	data, err := io.ReadAll(io.LimitReader(r, MaxSize+1))
	if err != nil {
		return ErrFormat
	}
	if len(data) > MaxSize {
		return oversizedAttachment
	}
	a.data = data
	a.Size = int64(len(data))
	a.SizeApproximate = false
	return inspectAttachment(*a, secret)
}

func mailTextType(kind string) bool {
	kind, _, _ = mime.ParseMediaType(kind)
	switch kind {
	case "application/json", "application/xml", "application/javascript", "application/x-ndjson", "application/yaml", "application/rtf":
		return true
	}
	return strings.HasPrefix(kind, "text/") || strings.HasSuffix(kind, "+xml") || strings.HasSuffix(kind, "+json")
}

// Account secrets must be checked even in binary data. Interpret prose
// only in text attachments, including text sent as application/octet-stream.
func inspectAttachment(file mailAttachment, secret string) error {
	b := file.data
	if secret != "" && bytes.Contains(b, []byte(secret)) {
		return cc.ErrResponseWithheld
	}
	if !mailTextType(file.Type) && !mailTextType(mime.TypeByExtension(path.Ext(file.Name))) && !mailTextType(http.DetectContentType(b)) {
		return nil
	}
	// Overlap covers URLs and codes split between chunks.
	const step = 192 << 10
	for start := 0; start < len(b); start += step {
		end := min(len(b), start+step+8192)
		if _, err := safeMail(displayBytes(b[start:end], ""), secret); err != nil {
			return err
		}
	}
	return nil
}

func (p *Client) saveAttachment(ctx context.Context, file mailAttachment, v auth.Credential) (json.RawMessage, error) {
	if p.Files == nil {
		return nil, cc.ErrUnavailable
	}
	base := cleanMailName(file.Name)
	ext := path.Ext(base)
	for i := 1; i <= 100; i++ {
		name := base
		if i > 1 {
			name = fmt.Sprintf("%s (%d)%s", strings.TrimSuffix(base, ext), i, ext)
		}
		rel := path.Join("workspace/your_files/mail", name)
		abs := path.Join(p.Files.Paths().AssistantHome, rel)
		if checked, e := p.Files.Paths().ModelPath(abs); e != nil || checked != rel {
			break
		}
		out, e := safeMail(map[string]any{"path": abs, "name": name, "size": file.Size}, v.Secret)
		if e != nil {
			return nil, e
		}
		// Disconnect/rebind during a fetch must not publish old account data.
		p.Mu.Lock()
		current, err := p.File.Load()
		if err != nil || current.Revision != v.Revision || ctx.Err() != nil {
			p.Mu.Unlock()
			return nil, cc.ErrConnect
		}
		err = p.Files.CreateExclusive(rel, file.data)
		p.Mu.Unlock()
		if err == nil {
			return out, nil
		}
		if !errors.Is(err, workspacefs.ErrConflict) && !errors.Is(err, fs.ErrExist) {
			break
		}
	}
	return nil, mailInvalid("附件没有保存，请检查助理主目录的可用空间和同名文件")
}

func (p *Client) localAttachment(file string, remaining int, secret string) (mailAttachment, error) {
	var a mailAttachment
	if p.Files == nil {
		return a, cc.ErrUnavailable
	}
	invalid := mailInvalid("附件无法读取，请用文件工具确认助理主目录内的文件路径，不能使用链接")
	rel, err := p.Files.Paths().ModelPath(file)
	if err != nil {
		return a, invalid
	}
	if workspacefs.PersonaID(rel) != "" {
		doc, e := p.Files.Read(workspacefs.ReadRequest{Path: rel})
		if e != nil || doc.Text == nil || !doc.EOF {
			return a, invalid
		}
		a.data = []byte(*doc.Text)
		if len(a.data) > remaining {
			return a, oversizedMail
		}
	} else {
		f, info, e := p.Files.OpenFile(rel)
		if e != nil {
			return a, invalid
		}
		defer f.Close()
		if info.Size > int64(remaining) {
			return a, oversizedMail
		}
		a.data = make([]byte, info.Size)
		if _, e := io.ReadFull(f, a.data); e != nil {
			return a, invalid
		}
		if n, e := f.Read(make([]byte, 1)); n != 0 || e != io.EOF {
			return a, invalid
		}
	}
	a.Name = path.Base(rel)
	a.Type, _, _ = mime.ParseMediaType(mime.TypeByExtension(path.Ext(rel)))
	if a.Type == "" {
		a.Type = "application/octet-stream"
	}
	a.Size = int64(len(a.data))
	if err := inspectAttachment(a, secret); err != nil {
		return a, err
	}
	return a, nil
}
