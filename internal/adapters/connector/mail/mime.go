package mail

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net/mail"
	"net/textproto"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/dearsprout/sprout/internal/adapters/connector/internal/guard"
	cc "github.com/dearsprout/sprout/internal/capabilities/connector"
	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
	"golang.org/x/net/html"
	"golang.org/x/net/html/charset"
	"golang.org/x/text/encoding/simplifiedchinese"
)

func safeMail(v any, secret string) (json.RawMessage, error) {
	raw, e := json.Marshal(v)
	if e != nil {
		return nil, cc.ErrResponseWithheld
	}
	if found, err := guard.DetectCredential(raw, secret); found || err != nil {
		return nil, cc.ErrResponseWithheld
	}
	return raw, nil
}

var ErrFormat = mailInvalid("邮件格式或编码无法识别，请在邮箱中查看")

const maxMailHeader = 256 << 10
const maxMailText = 1 << 20

func decodedPart(r io.Reader, encoding string) (io.Reader, error) {
	switch strings.ToLower(strings.TrimSpace(encoding)) {
	case "base64":
		return base64.NewDecoder(base64.StdEncoding, r), nil
	case "quoted-printable":
		return quotedprintable.NewReader(r), nil
	case "7bit", "8bit", "binary", "":
		return r, nil
	default:
		return nil, ErrFormat
	}
}

// Some servers return raw 8-bit headers and text labeled UTF-8 even for
// GBK mail. Never apply these display repairs to recipient selection.
func displayBytes(b []byte, label string) string {
	switch strings.ToLower(strings.TrimSpace(label)) {
	case "", "ascii", "us-ascii", "utf8", "utf-8":
	default:
		if enc, _ := charset.Lookup(label); enc != nil {
			if text, err := enc.NewDecoder().Bytes(b); err == nil && !bytes.ContainsRune(text, utf8.RuneError) {
				return string(text)
			}
		}
	}
	if utf8.Valid(b) {
		return string(b)
	}
	if text, err := simplifiedchinese.GB18030.NewDecoder().Bytes(b); err == nil && !bytes.ContainsRune(text, utf8.RuneError) {
		return string(text)
	}
	return strings.ToValidUTF8(string(b), "�")
}

func displayCharset(label string, input io.Reader) (io.Reader, error) {
	b, err := io.ReadAll(input)
	if err != nil {
		return nil, err
	}
	return strings.NewReader(displayBytes(b, label)), nil
}

func displayHeader(value string) string {
	decoder := mime.WordDecoder{CharsetReader: displayCharset}
	if decoded, err := decoder.DecodeHeader(value); err == nil {
		value = decoded
	}
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || unicode.Is(unicode.Zl, r) || unicode.Is(unicode.Zp, r) {
			return ' '
		}
		return r
	}, displayBytes([]byte(value), ""))
}

func mailText(r io.Reader, mediaType, cs, secret string, strict bool) (string, error) {
	return decodeMailText(r, mediaType, cs, secret, strict, false)
}
func decodeMailText(r io.Reader, mediaType, cs, secret string, strict, markQuotes bool) (string, error) {
	if strict && cs != "" && !strings.EqualFold(cs, "utf-8") {
		var err error
		r, err = charset.NewReaderLabel(cs, r)
		if err != nil {
			return "", ErrFormat
		}
	}
	raw, e := io.ReadAll(io.LimitReader(r, maxMailText+1))
	if e != nil || len(raw) > maxMailText {
		return "", ErrFormat
	}
	text := string(raw)
	if strict {
		if !utf8.Valid(raw) || bytes.ContainsRune(raw, utf8.RuneError) {
			return "", ErrFormat
		}
	} else {
		text = displayBytes(raw, cs)
		if len(text) > maxMailText {
			return "", ErrFormat
		}
	}
	if _, e := safeMail(text, secret); e != nil {
		return "", e
	}
	if mediaType == "text/html" {
		doc, e := html.Parse(strings.NewReader(text))
		if e != nil {
			return "", ErrFormat
		}
		var plain strings.Builder
		var walk func(*html.Node)
		walk = func(n *html.Node) {
			if n.Type == html.TextNode {
				plain.WriteString(n.Data)
			}
			if n.Type == html.ElementNode {
				if markQuotes {
					quoted := n.Data == "blockquote"
					for _, a := range n.Attr {
						if a.Key == "class" || a.Key == "id" {
							for _, v := range strings.Fields(strings.ToLower(a.Val)) {
								switch v {
								case "gmail_quote", "gmail_quote_container", "yahoo_quoted", "divrplyfwdmsg", "moz-cite-prefix", "mailoriginal", "qqmail_quote", "netease_mail_quote":
									quoted = true
								}
							}
						}
					}
					if quoted {
						plain.WriteString("\n> ")
					}
				}
				switch n.Data {
				case "script", "style", "head", "iframe", "object", "img", "svg", "template":
					return
				case "br", "div", "p", "li", "tr":
					plain.WriteByte('\n')
				}
				for _, a := range n.Attr {
					if a.Key == "href" {
						if _, err := safeMail(a.Val, secret); err != nil {
							e = err
							return
						}
					}
				}
			}
			for child := n.FirstChild; child != nil; child = child.NextSibling {
				walk(child)
			}
		}
		walk(doc)
		if e != nil {
			return "", e
		}
		text = strings.TrimSpace(plain.String())
	}
	if _, e := safeMail(text, secret); e != nil {
		return "", e
	}
	return text, nil
}

type mailAttachment struct {
	Index           int    `json:"index"`
	Name            string `json:"name"`
	Type            string `json:"type"`
	Size            int64  `json:"size"`
	SizeApproximate bool   `json:"sizeApproximate,omitempty"`
	data            []byte
}

func (a mailAttachment) Bytes() []byte { return a.data }

type Received struct {
	header         mail.Header
	flags          []imap.Flag
	size           int64
	digest         [sha256.Size]byte
	Subject, Body  string
	Files          []mailAttachment
	complex, plain bool
	incomplete     bool
	parts          int
}

// Only draft edits and sends need the exact wire message for comparison
// immediately before mutation. Stream it without collecting a second copy.
func fetchDraft(c *imapclient.Client, uid imap.UID, secret string, budget int64) (*Received, error) {
	sec := &imap.FetchItemBodySection{Peek: true, Partial: &imap.SectionPartial{Size: budget + 1}}
	cmd := c.Fetch(imap.UIDSetNum(uid), &imap.FetchOptions{UID: true, Flags: true, RFC822Size: true, BodySection: []*imap.FetchItemBodySection{sec}})
	defer cmd.Close()
	row := cmd.Next()
	if row == nil {
		if cmd.Close() != nil {
			return nil, cc.ErrProviderUnreachable
		}
		return nil, ErrStale
	}
	m := &Received{Files: []mailAttachment{}}
	var got imap.UID
	var size int64
	for item := row.Next(); item != nil; item = row.Next() {
		switch x := item.(type) {
		case imapclient.FetchItemDataUID:
			got = x.UID
		case imapclient.FetchItemDataFlags:
			m.flags = x.Flags
		case imapclient.FetchItemDataRFC822Size:
			size = x.Size
		case imapclient.FetchItemDataBodySection:
			if x.Literal == nil || m.header != nil || len(x.Section.Part) != 0 || x.Section.Specifier != "" {
				return nil, ErrFormat
			}
			if x.Literal.Size() > budget {
				return nil, oversizedMail
			}
			if e := m.Parse(x.Literal, secret); e != nil {
				return nil, e
			}
		}
	}
	if cmd.Close() != nil {
		return nil, cc.ErrProviderUnreachable
	}
	if size > budget {
		return nil, oversizedMail
	}
	if got != uid || m.header == nil || size != m.size {
		return nil, ErrStale
	}
	return m, nil
}

func (m *Received) Parse(src io.Reader, secret string) error {
	hash := sha256.New()
	wire := &io.LimitedReader{R: io.TeeReader(src, hash), N: MaxSize + 1}
	// Bound the top-level header separately and keep the buffered body.
	headerLimit := &io.LimitedReader{R: wire, N: maxMailHeader}
	msg, err := mail.ReadMessage(headerLimit)
	if err != nil || headerLimit.N == 0 {
		return ErrFormat
	}
	headerLimit.N = MaxSize + 1
	m.header = msg.Header
	if err := m.checkHeader(secret, true); err != nil {
		return err
	}
	if e := m.part(textproto.MIMEHeader(msg.Header), msg.Body, secret, 0); e != nil {
		return e
	}
	if _, e := io.Copy(io.Discard, msg.Body); e != nil {
		return ErrFormat
	}
	if wire.N == 0 {
		return oversizedMail
	}
	m.size = MaxSize + 1 - wire.N
	copy(m.digest[:], hash.Sum(nil))
	_, err = safeMail([]any{m.Subject + " " + m.Body, m.Files}, secret)
	return err
}

func (m *Received) checkHeader(secret string, strict bool) error {
	decoder := mime.WordDecoder{CharsetReader: charset.NewReaderLabel}
	for _, key := range []string{"From", "To", "Cc", "Bcc", "Reply-To", "Subject"} {
		for i, value := range m.header[key] {
			var decoded string
			if strict {
				var err error
				decoded, err = decoder.DecodeHeader(value)
				if err != nil || !utf8.ValidString(decoded) || strings.ContainsAny(decoded, "\x00\r\n") {
					return ErrFormat
				}
			} else {
				decoded = displayHeader(value)
			}
			if _, e := safeMail(decoded, secret); e != nil {
				return e
			}
			if key == "Subject" && i == 0 {
				m.Subject = decoded
			}
		}
	}
	return nil
}

func (m *Received) part(h textproto.MIMEHeader, r io.Reader, secret string, depth int) error {
	m.parts++
	if depth > 12 || m.parts > 120 {
		return ErrFormat
	}
	ct := h.Get("Content-Type")
	if ct == "" {
		ct = "text/plain"
	}
	kind, params, e := mime.ParseMediaType(ct)
	if e != nil {
		return ErrFormat
	}
	var disp, name string
	if d := h.Get("Content-Disposition"); d != "" {
		var p map[string]string
		disp, p, e = mime.ParseMediaType(d)
		if e != nil {
			return ErrFormat
		}
		name = p["filename"]
	}
	if name == "" {
		name = params["name"]
	}
	if strings.HasPrefix(kind, "multipart/") && disp != "attachment" && name == "" {
		if kind != "multipart/mixed" {
			m.complex = true
		}
		if params["boundary"] == "" {
			return ErrFormat
		}
		reader := multipart.NewReader(r, params["boundary"])
		for {
			child, e := reader.NextRawPart()
			if e == io.EOF {
				return nil
			}
			if e != nil {
				return ErrFormat
			}
			if e = m.part(child.Header, child, secret, depth+1); e != nil {
				return e
			}
		}
	}
	r, e = decodedPart(r, h.Get("Content-Transfer-Encoding"))
	if e != nil {
		return e
	}
	if disp != "attachment" && name == "" && (kind == "text/plain" || kind == "text/html") {
		text, err := mailText(r, kind, params["charset"], secret, true)
		if err != nil {
			return err
		}
		return m.addBody(text, kind, params["format"], secret)
	}
	if len(m.Files) >= 50 {
		return mailInvalid("这封邮件超过 50 个附件，请在邮箱中处理")
	}
	if disp == "inline" || h.Get("Content-ID") != "" || strings.HasPrefix(kind, "multipart/") {
		m.complex = true
	}
	decoder := mime.WordDecoder{CharsetReader: charset.NewReaderLabel}
	name, e = decoder.DecodeHeader(name)
	if e != nil {
		return ErrFormat
	}
	index := len(m.Files) + 1
	if name == "" {
		name = fmt.Sprintf("附件-%d", index)
	}
	if _, e = safeMail(name, secret); e != nil {
		return e
	}
	file := mailAttachment{Index: index, Name: cleanMailName(name), Type: kind}
	if err := file.read(r, secret); err != nil {
		return err
	}
	m.Files = append(m.Files, file)
	return nil
}

func (m *Received) addBody(text, kind, format, secret string) error {
	if _, err := safeMail(m.Subject+" "+text, secret); err != nil {
		return err
	}
	if kind != "text/plain" || m.plain || format != "" {
		m.complex = true
	}
	if !m.plain {
		m.Body = text
		m.plain = kind == "text/plain"
	} else if kind == "text/plain" {
		if len(m.Body)+len(text)+1 > maxMailText {
			return ErrFormat
		}
		m.Body += "\n" + text
	}
	return nil
}

func (m *Received) addresses(key string) ([]string, error) {
	out := []string{}
	parser := mail.AddressParser{WordDecoder: &mime.WordDecoder{CharsetReader: charset.NewReaderLabel}}
	for _, line := range m.header[textproto.CanonicalMIMEHeaderKey(key)] {
		if strings.TrimSpace(line) == "" {
			continue
		}
		addrs, e := parser.ParseList(line)
		if e != nil || len(addrs) == 0 {
			return nil, mailInvalid("邮件中的地址无法完整识别，请到邮箱核对后再操作")
		}
		for _, a := range addrs {
			out = append(out, a.Address)
		}
	}
	return out, nil
}

func (m *Received) content(id, folder string, offset int, secret string) (json.RawMessage, error) {
	out := map[string]any{"messageId": id, "folder": folder, "date": displayHeader(m.header.Get("Date")), "subject": m.Subject, "attachments": m.Files,
		"unread": !hasFlag(m.flags, imap.FlagSeen), "starred": hasFlag(m.flags, imap.FlagFlagged), "draft": hasFlag(m.flags, imap.FlagDraft)}
	for _, key := range []string{"To", "Cc", "From", "Reply-To"} {
		addresses, e := m.addresses(key)
		if e != nil {
			addresses = []string{}
			for _, line := range m.header[textproto.CanonicalMIMEHeaderKey(key)] {
				addresses = append(addresses, displayHeader(line))
			}
		}
		switch key {
		case "From":
			if len(addresses) > 0 {
				out["from"] = addresses[0]
			}
			out["replyTo"] = addresses
		case "Reply-To":
			if len(addresses) > 0 {
				out["replyTo"] = addresses
			}
		default:
			out[strings.ToLower(key)] = addresses
		}
	}
	if m.incomplete {
		out["warning"] = "部分正文格式或编码无法识别，已跳过"
	}
	chars := []rune(m.Body)
	end := min(len(chars), offset+6000)
	out["body"] = string(chars[min(offset, end):end])
	if end < len(chars) {
		out["nextOffset"] = end
	}
	return safeMail(out, secret)
}
