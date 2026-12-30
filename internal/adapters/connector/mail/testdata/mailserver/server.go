package mailserver

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"net/textproto"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

type Server struct {
	maxSize                      int
	t                            *testing.T
	Caps, Raw, Flags             string
	SearchHits                   string
	PostLoginCaps                string
	DropIdle, SMTPAuth, DropData bool
	UIDNext                      int
	Validity                     int
	Messages                     map[int]Message
	Boxes                        []string
	SentAtSearch                 int
	StallPart                    string

	RejectCharset, AutoSent, DelayedSent bool
	FailAppend, FailCopy, Missing        bool
	DropStore, FailSearch, StallSearch   bool

	mu                              sync.Mutex
	log, Appends, Deliveries, Rcpts []string
}

const Parts = "Date: Mon, 12 Jan 2026 10:30:00 +0800\r\n" +
	"Message-ID: <last@example.org>\r\n" +
	"References: <root@example.org>\r\n" +
	" <parent@example.org>\r\n" +
	"MIME-Version: 1.0\r\n" +
	"Content-Type: multipart/mixed; boundary=parts\r\n" +
	"\r\n" +
	"--parts\r\n" +
	"Content-Type: text/plain; charset=utf-8\r\n" +
	"\r\n" +
	"春天的正文\r\n" +
	"--parts\r\n" +
	"Content-Type: application/octet-stream\r\n" +
	"Content-Disposition: attachment; filename*=utf-8''..%2F..%2F%E5%90%88%E5%90%8C.bin\r\n" +
	"Content-Transfer-Encoding: base64\r\n" +
	"\r\n" +
	"AAECAwQ=\r\n" +
	"--parts--\r\n"

const Sample = "From: first@example.org\r\n" +
	"Reply-To: reply@example.org\r\n" +
	"To: me@qq.com, second@example.org, reply@example.org\r\n" +
	"Cc: SECOND@example.org, third@example.org, ME@qq.com\r\n" +
	"Subject: =?UTF-8?B?5ZCI5ZCM?=\r\n" + Parts

const Draft = "From: me@qq.com\r\nTo: one@example.org\r\nCc: two@example.org\r\nBcc: blind@example.org\r\nSubject: draft\r\n" + Parts

func New(t *testing.T, maxSize int) *Server {
	return &Server{maxSize: maxSize, t: t, Caps: "UIDPLUS MOVE SPECIAL-USE", Validity: 93, SearchHits: "7", Raw: Sample, Flags: "\\Flagged"}
}
func (f *Server) Trace() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return strings.Join(f.log, "\n")
}
func (f *Server) record(dst *[]string, s string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	*dst = append(*dst, s)
}
func (f *Server) InboxConn() net.Conn {
	client, server := net.Pipe()
	_ = server.SetDeadline(time.Now().Add(10 * time.Second))
	go f.serveIMAP(server)
	return client
}

func (f *Server) serveIMAP(conn net.Conn) {
	defer conn.Close()
	caps := "IMAP4rev1 " + f.Caps
	fmt.Fprintf(conn, "* OK [CAPABILITY %s] ready\r\n", caps)
	r := bufio.NewReader(conn)
	searches := 0
	for {
		line, e := r.ReadString('\n')
		if e != nil {
			return
		}
		tag, cmd, _ := strings.Cut(strings.TrimSpace(line), " ")
		if !strings.HasPrefix(cmd, "LOGIN ") {
			f.record(&f.log, cmd)
		}
		reply := "OK done"
		switch {
		case strings.HasPrefix(cmd, "LOGIN "):
			if f.PostLoginCaps != "" {
				caps = "IMAP4rev1 " + f.PostLoginCaps
			}
			reply = "OK [CAPABILITY " + caps + "] logged in"
		case cmd == "IDLE":
			fmt.Fprint(conn, "+ idling\r\n")
			if f.DropIdle {
				return
			}
			fmt.Fprint(conn, "* 3 EXISTS\r\n")
			line, e := r.ReadString('\n')
			if e != nil || strings.TrimSpace(line) != "DONE" {
				return
			}
			f.record(&f.log, "DONE")
		case cmd == "CAPABILITY":
			fmt.Fprintf(conn, "* CAPABILITY %s\r\n", caps)
		case cmd == "ENABLE UTF8=ACCEPT":
			fmt.Fprint(conn, "* ENABLED UTF8=ACCEPT\r\n")
		case strings.HasPrefix(cmd, "LIST "):
			for _, box := range append([]string{`() "/" INBOX`, `() "/" "&mHl27g-"`, `(\Sent) "/" "Outbox"`, `() "/" "Sent"`, `() "/" "Drafts"`, `(\Trash) "/" "Bin"`, `(\Archive) "/" "Archive"`, `(\Noselect) "/" "root"`}, f.Boxes...) {
				fmt.Fprintf(conn, "* LIST %s\r\n", box)
			}
		case strings.HasPrefix(cmd, "STATUS "):
			fmt.Fprintf(conn, "* STATUS %s (MESSAGES 5 UNSEEN 2)\r\n", strings.Fields(cmd)[1])
		case strings.HasPrefix(cmd, "EXAMINE "), strings.HasPrefix(cmd, "SELECT "):
			fmt.Fprintf(conn, "* 2 EXISTS\r\n* OK [UIDVALIDITY %d] valid\r\n", f.Validity)
			if f.UIDNext != 0 {
				fmt.Fprintf(conn, "* OK [UIDNEXT %d] next\r\n", f.UIDNext)
			}
			reply = "OK [READ-WRITE] selected"
			if strings.HasPrefix(cmd, "EXAMINE ") {
				reply = "OK [READ-ONLY] selected"
			}
		case strings.HasPrefix(cmd, "UID SEARCH "):
			if strings.Contains(cmd, "CHARSET") && f.RejectCharset {
				reply = "NO [BADCHARSET (US-ASCII)] no utf8"
				break
			}
			for strings.HasSuffix(cmd, "}") {
				i := strings.LastIndexByte(cmd, '{')
				n, _ := strconv.Atoi(cmd[i+1 : len(cmd)-1])
				fmt.Fprint(conn, "+ ready\r\n")
				data := make([]byte, n)
				if _, e = io.ReadFull(r, data); e != nil {
					return
				}
				rest, _ := r.ReadString('\n')
				cmd = string(data) + strings.TrimSuffix(rest, "\r\n")
				f.record(&f.log, cmd)
			}
			if strings.Contains(cmd, "Message-ID") {
				if f.StallSearch {
					_, _ = io.Copy(io.Discard, conn)
					return
				}
				if f.FailSearch {
					reply = "NO failed"
					break
				}
				searches++
				if !f.AutoSent && !(f.DelayedSent && searches > 1) && (f.SentAtSearch == 0 || searches < f.SentAtSearch) {
					fmt.Fprint(conn, "* SEARCH\r\n")
					break
				}
			}
			fmt.Fprintf(conn, "* SEARCH %s\r\n", f.SearchHits)
		case strings.HasPrefix(cmd, "UID FETCH "):
			if f.Missing {
				break
			}
			switch {
			case strings.Contains(cmd, "BODY.PEEK["), strings.Contains(cmd, "ENVELOPE"), strings.Contains(cmd, "BODYSTRUCTURE"):
				f.fetch(conn, cmd)
			default:
				fmt.Fprintf(conn, "* 1 FETCH (UID 7 FLAGS (%s))\r\n", f.Flags)
				if strings.Contains(cmd, " 7:8 ") {
					fmt.Fprintf(conn, "* 2 FETCH (UID 8 FLAGS (%s))\r\n", f.Flags)
				}
			}
		case strings.HasPrefix(cmd, "UID STORE "):
			if f.DropStore {
				return
			}
		case strings.HasPrefix(cmd, "UID COPY "):
			if f.FailCopy {
				reply = "NO no space"
			}
		case strings.HasPrefix(cmd, "UID MOVE "), strings.HasPrefix(cmd, "UID EXPUNGE "):
		case strings.HasPrefix(cmd, "APPEND "):
			i := strings.LastIndexByte(cmd, '{')
			n, err := strconv.Atoi(cmd[i+1 : len(cmd)-1])
			if err != nil || n > f.maxSize {
				f.t.Error("bad literal length")
				return
			}
			fmt.Fprint(conn, "+ continue\r\n")
			data := make([]byte, n)
			if _, e = io.ReadFull(r, data); e != nil {
				return
			}
			end, _ := r.ReadString('\n')
			if end != "\r\n" {
				f.t.Error("bad append length")
				return
			}
			f.record(&f.Appends, string(data))
			reply = "OK [APPENDUID 93 8] appended"
			if f.FailAppend {
				reply = "NO rejected"
			}
		default:
			f.t.Errorf("unexpected IMAP command %q", cmd)
			return
		}
		fmt.Fprintf(conn, "%s %s\r\n", tag, reply)
	}
}

func (f *Server) SMTPConn() net.Conn {
	client, server := net.Pipe()
	_ = server.SetDeadline(time.Now().Add(10 * time.Second))
	go func() {
		defer server.Close()
		fmt.Fprint(server, "220 local ESMTP\r\n")
		r := textproto.NewReader(bufio.NewReader(server))
		for {
			line, e := r.ReadLine()
			if e != nil {
				return
			}
			if f.SMTPAuth && strings.HasPrefix(line, "EHLO ") {
				fmt.Fprint(server, "250-localhost\r\n250 AUTH PLAIN\r\n")
				continue
			}
			if f.SMTPAuth && strings.HasPrefix(line, "AUTH PLAIN ") {
				f.record(&f.log, "AUTH")
				fmt.Fprint(server, "235 authenticated\r\n")
				continue
			}
			f.record(&f.log, line)
			if strings.HasPrefix(line, "RCPT TO:") {
				f.record(&f.Rcpts, line)
			}
			if line == "DATA" {
				fmt.Fprint(server, "354 ready\r\n")
				data, e := r.ReadDotBytes()
				if e != nil {
					return
				}
				f.record(&f.Deliveries, string(data))
				if f.DropData {
					return
				}
			}
			fmt.Fprint(server, "250 ok\r\n")
		}
	}()
	return client
}

// The wire message and the IMAP server's parsed view can differ, e.g. a
// provider may normalize parameters or report a very large unrequested part.
type Message struct {
	Raw, Subject, Structure string
	Parts                   map[string]string
}

var fixturePeek = regexp.MustCompile(`BODY\.PEEK\[([^\]]*)\](?:<0\.(\d+)>)?`)

func (f *Server) fetch(c net.Conn, cmd string) {
	for _, span := range strings.Split(strings.Fields(cmd)[2], ",") {
		lo, hi, pair := strings.Cut(span, ":")
		first, _ := strconv.Atoi(lo)
		last := first
		if pair {
			last, _ = strconv.Atoi(hi)
		}
		for uid := first; uid <= last; uid++ {
			m := f.Messages[uid]
			if m.Raw == "" {
				m.Raw = f.Raw
			}
			if m.Subject == "" {
				m.Subject = "合同"
			}
			header, _, _ := strings.Cut(m.Raw, "\r\n\r\n")
			if m.Structure == "" && strings.Contains(cmd, "BODY") {
				parts := strings.Split(m.Raw, "--parts\r\n")
				if len(parts) == 3 {
					_, body, _ := strings.Cut(parts[1], "\r\n\r\n")
					_, file, _ := strings.Cut(parts[2], "\r\n\r\n")
					body = strings.TrimSuffix(body, "\r\n")
					file = strings.TrimSuffix(file, "\r\n--parts--\r\n")
					enc := "base64"
					if strings.Contains(parts[2], "Encoding: 8bit") {
						enc = "8bit"
					}
					m.Structure = fmt.Sprintf(`(("TEXT" "PLAIN" ("CHARSET" "utf-8") NIL NIL "8bit" %d 1)("APPLICATION" "OCTET-STREAM" NIL NIL NIL "%s" %d NIL ("attachment" ("filename*" "utf-8''..%%2F..%%2F%%E5%%90%%88%%E5%%90%%8C.bin"))) "MIXED")`, len(body), enc, len(file))
					m.Parts = map[string]string{"1": body, "2": file}
				}
			}
			fmt.Fprintf(c, "* %d FETCH (UID %d FLAGS (%s)", uid, uid, f.Flags)
			if strings.Contains(cmd, "RFC822.SIZE") {
				fmt.Fprintf(c, " RFC822.SIZE %d", len(m.Raw))
			}
			if strings.Contains(cmd, "ENVELOPE") {
				fmt.Fprintf(c, ` ENVELOPE (NIL "%s" (("小王" NIL "first" "example.org")) NIL NIL (("小赵" NIL "me" "qq.com")) ((NIL NIL "third" "example.org")) NIL NIL NIL)`, m.Subject)
			}
			if strings.Contains(cmd, "BODYSTRUCTURE") {
				fmt.Fprintf(c, " BODYSTRUCTURE %s", m.Structure)
			}
			for _, match := range fixturePeek.FindAllStringSubmatch(cmd, -1) {
				part := match[1]
				if f.StallPart != "" && f.StallPart == part {
					_, _ = io.Copy(io.Discard, c)
					return
				}
				body, ok := m.Parts[part]
				switch part {
				case "":
					body = m.Raw
				case "HEADER":
					body = header + "\r\n\r\n"
				default:
					if !ok {
						fmt.Fprintf(c, " BODY[%s] NIL", part)
						continue
					}
				}
				offset := ""
				if match[2] != "" {
					n, _ := strconv.Atoi(match[2])
					body = body[:min(n, len(body))]
					offset = "<0>"
				}
				fmt.Fprintf(c, " BODY[%s]%s {%d}\r\n%s", part, offset, len(body), body)
			}
			fmt.Fprint(c, ")\r\n")
		}
	}
}
