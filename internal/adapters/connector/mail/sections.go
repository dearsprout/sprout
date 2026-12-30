package mail

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/mail"
	"net/url"
	"slices"
	"strings"
	"time"

	cc "github.com/dearsprout/sprout/internal/capabilities/connector"
	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
)

type mailSection struct {
	path                    []int
	kind, encoding, charset string
	size                    int64
	file                    int // zero for a body part, otherwise the public one-based index
}

// RFC 2231 parameters may be returned verbatim or already decoded by
// the server. Only use parameter values as data, never as IMAP syntax.
func mailParam(params map[string]string, key string) string {
	value := params[key]
	encoded, ok := params[key+"*"]
	if !ok {
		var parts strings.Builder
		for i := 0; i < len(params); i++ {
			k := fmt.Sprintf("%s*%d", key, i)
			next, found := params[k+"*"]
			if !found {
				next, found = params[k]
			}
			if !found {
				break
			}
			parts.WriteString(next)
		}
		encoded = parts.String()
	}
	if encoded != "" {
		cs, rest, ok := strings.Cut(encoded, "'")
		_, data, hasLang := strings.Cut(rest, "'")
		if ok && hasLang {
			if raw, err := url.PathUnescape(data); err == nil {
				return displayBytes([]byte(raw), cs)
			}
		}
		if value == "" {
			value = encoded
		}
	}
	return displayHeader(strings.Trim(value, `"`))
}

func (m *Received) sections(bs imap.BodyStructure, secret string) ([]mailSection, error) {
	var parts []mailSection
	var err error
	bs.Walk(func(path []int, node imap.BodyStructure) bool {
		if err != nil {
			return false
		}
		m.parts++
		if len(path) > 12 || m.parts > 120 {
			err = ErrFormat
			return false
		}
		sec := mailSection{path: slices.Clone(path), kind: node.MediaType(), size: -1}
		var name string
		attached := false
		if disp := node.Disposition(); disp != nil {
			attached = strings.EqualFold(disp.Value, "attachment")
			name = mailParam(disp.Params, "filename")
		}
		switch n := node.(type) {
		case *imap.BodyStructureMultiPart:
			if name == "" && n.Extended != nil {
				name = mailParam(n.Extended.Params, "name")
			}
			if len(path) == 0 || (!attached && name == "") {
				return true
			}
		case *imap.BodyStructureSinglePart:
			if name == "" {
				name = mailParam(n.Params, "name")
			}
			sec.encoding, sec.charset, sec.size = n.Encoding, n.Params["charset"], int64(n.Size)
			if !attached && name == "" && (sec.kind == "text/plain" || sec.kind == "text/html") {
				parts = append(parts, sec)
				return false
			}
		}
		if len(m.Files) >= 50 {
			err = mailInvalid("这封邮件超过 50 个附件，请在邮箱中处理")
			return false
		}
		sec.file = len(m.Files) + 1
		if name == "" {
			name = fmt.Sprintf("附件-%d", sec.file)
		}
		if _, err = safeMail(name, secret); err != nil {
			return false
		}
		file := mailAttachment{Index: sec.file, Name: cleanMailName(name), Type: sec.kind, Size: max(0, sec.size), SizeApproximate: sec.size < 0}
		switch strings.ToLower(sec.encoding) {
		case "base64":
			// BODYSTRUCTURE counts line breaks and padding too.
			file.Size = file.Size * 3 / 4
			file.SizeApproximate = true
		case "quoted-printable":
			file.SizeApproximate = true
		}
		m.Files = append(m.Files, file)
		parts = append(parts, sec)
		return false
	})
	if err != nil {
		return nil, err
	}
	_, err = safeMail(m.Files, secret)
	return parts, err
}

// Stream one requested section. Some providers report inaccurate sizes in
// BODYSTRUCTURE, so a mismatch never hides body text. An attachment shorter
// than declared is refused rather than saved or sent incomplete.
func (s mailSection) read(c *imapclient.Client, uid imap.UID, limit int64, consume func(imap.LiteralReader) error) error {
	sec := &imap.FetchItemBodySection{Part: s.path, Peek: true, Partial: &imap.SectionPartial{Size: limit + 1}}
	cmd := c.Fetch(imap.UIDSetNum(uid), &imap.FetchOptions{UID: true, BodySection: []*imap.FetchItemBodySection{sec}})
	defer cmd.Close()
	var got imap.UID
	var seen bool
	if row := cmd.Next(); row != nil {
		for item := row.Next(); item != nil; item = row.Next() {
			switch x := item.(type) {
			case imapclient.FetchItemDataUID:
				got = x.UID
			case imapclient.FetchItemDataBodySection:
				if seen || x.Literal == nil || !x.MatchCommand(sec) || x.Literal.Size() > limit || s.file > 0 && x.Literal.Size() < s.size {
					return ErrFormat
				}
				seen = true
				if err := consume(x.Literal); err != nil {
					return err
				}
			}
		}
	}
	if err := cmd.Close(); err != nil {
		var status *imap.Error
		if errors.As(err, &status) {
			return ErrFormat
		}
		return cc.ErrProviderUnreachable
	}
	if got != uid {
		return ErrStale
	}
	if !seen {
		return ErrFormat
	}
	return nil
}

// One traversal supplies the public attachment numbers for read, download
// and forward. A search shares its byte budget across all candidates.
type mailFetch struct {
	command    string
	index      int
	subject    string
	budget     int64
	rawHeader  []byte
	outer      string
	firstPlain bool
	received   time.Time
}

func (f *mailFetch) wants(s mailSection) bool {
	if f.command == "download_attachment" {
		return s.file == f.index
	}
	return s.file == 0 || f.command == "forward"
}

func (f *mailFetch) fetch(c *imapclient.Client, uid imap.UID, secret string) (*Received, error) {
	header := &imap.FetchItemBodySection{Specifier: imap.PartSpecifierHeader, Peek: true, Partial: &imap.SectionPartial{Size: maxMailHeader + 1}}
	opts := &imap.FetchOptions{UID: true, InternalDate: f.command == "mailbox", Flags: true, BodyStructure: &imap.FetchItemBodyStructure{Extended: true}}
	if f.command != "search" && f.command != "download_attachment" {
		opts.BodySection = []*imap.FetchItemBodySection{header}
	}
	rows, err := c.Fetch(imap.UIDSetNum(uid), opts).Collect()
	if err != nil {
		var status *imap.Error
		if errors.As(err, &status) {
			return nil, ErrFormat
		}
		return nil, cc.ErrProviderUnreachable
	}
	if len(rows) != 1 || rows[0].UID != uid {
		return nil, ErrStale
	}
	row := rows[0]
	if row.BodyStructure == nil {
		return nil, ErrFormat
	}
	m := &Received{flags: row.Flags, Subject: f.subject, Files: []mailAttachment{}}
	hash := sha256.New()
	if len(opts.BodySection) > 0 {
		raw := row.FindBodySection(header)
		if len(raw) == 0 || len(raw) > maxMailHeader {
			return nil, ErrFormat
		}
		msg, e := mail.ReadMessage(bytes.NewReader(raw))
		if e != nil {
			return nil, ErrFormat
		}
		m.header = msg.Header
		if f.command == "mailbox" {
			f.rawHeader = raw
			f.received = row.InternalDate
		}
		if e = m.checkHeader(secret, false); e != nil {
			return nil, e
		}
		hash.Write(raw)
		_ = json.NewEncoder(hash).Encode(row.BodyStructure)
	}
	parts, err := m.sections(row.BodyStructure, secret)
	if err != nil {
		return nil, err
	}
	if f.command == "download_attachment" && (f.index < 1 || f.index > len(m.Files)) {
		return nil, mailInvalid("没有这个序号的附件，请重新读取邮件")
	}
	readable := false
	for _, s := range parts {
		if !f.wants(s) {
			continue
		}
		err = f.readPart(c, uid, secret, m, s, hash)
		if err != nil {
			if !errors.Is(err, ErrFormat) || f.command != "read" {
				return nil, err
			}
			m.incomplete = true
			continue
		}
		if s.file == 0 {
			readable = true
		}
	}
	if m.incomplete && !readable && len(m.Files) == 0 {
		return nil, ErrFormat
	}
	if _, err = safeMail(m.Subject+" "+m.Body, secret); err != nil {
		return nil, err
	}
	copy(m.digest[:], hash.Sum(nil))
	return m, nil
}

func (f *mailFetch) readPart(c *imapclient.Client, uid imap.UID, secret string, m *Received, s mailSection, hash io.Writer) error {
	limit := f.budget
	if s.file == 0 {
		if s.size > 4*maxMailText {
			return ErrFormat
		}
		limit = min(limit, 4*maxMailText)
	}
	if f.command == "download_attachment" {
		switch strings.ToLower(strings.TrimSpace(s.encoding)) {
		case "base64", "quoted-printable":
			limit = maxMailWirePart
		default:
			limit = MaxSize
		}
		if s.size > limit {
			return oversizedAttachment
		}
	} else if s.size > f.budget {
		if f.command == "read" {
			return ErrFormat
		}
		return oversizedMail
	}
	return s.read(c, uid, limit, func(raw imap.LiteralReader) error {
		f.budget -= raw.Size()
		r, e := decodedPart(io.TeeReader(raw, hash), s.encoding)
		if e != nil {
			return e
		}
		if s.file > 0 {
			return m.Files[s.file-1].read(r, secret)
		}
		text, e := decodeMailText(r, s.kind, s.charset, secret, false, f.command == "mailbox")
		if e != nil {
			return e
		}
		if f.command == "mailbox" && !f.firstPlain && (s.kind == "text/plain" || f.outer == "") {
			f.outer = text
			f.firstPlain = s.kind == "text/plain"
		}
		return m.addBody(text, s.kind, "", secret)
	})
}
