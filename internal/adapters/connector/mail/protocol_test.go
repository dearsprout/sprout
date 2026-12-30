package mail

import (
	"archive/zip"
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"io"
	"math/rand/v2"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/connector/internal/auth"
	cc "github.com/dearsprout/sprout/internal/capabilities/connector"
	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-smtp"
)

func TestMailProtectsBeforePagingAndDropsActiveHTML(t *testing.T) {

	for _, s := range []string{"你的验证码是 123456", "<span>登录码</span> 987654", "<a href='https://mail.example.com/magic-link/a1234567890abcd'>点击查看</a>", "<a href='https://example.com/reset-password?token=abcde1234567890'>重置</a>", strings.Repeat("a", 6100) + "fixture-password"} {
		if _, e := mailText(strings.NewReader(s), "text/html", "", "fixture-password", false); !errors.Is(e, cc.ErrResponseWithheld) {
			t.Fatal("released protected mail")
		}
	}
	text, e := mailText(strings.NewReader("<p>你好</p><script>secret</script><img src='https://tracking.example/'><b>世界</b>"), "text/html", "", "fixture-password", false)
	if e != nil || text != "你好世界" {
		t.Fatal(text, e)
	}
}

func TestNeteaseIMAPIDAndPeek(t *testing.T) {
	client, server := net.Pipe()
	_ = client.SetDeadline(time.Now().Add(5 * time.Second))
	_ = server.SetDeadline(time.Now().Add(5 * time.Second))
	done := make(chan bool, 1)
	go func() {
		defer server.Close()
		_, _ = io.WriteString(server, "* OK [CAPABILITY IMAP4rev1 ID] ready\r\n")
		scanner := bufio.NewScanner(server)
		id, peek := false, false
		defer func() { done <- id && peek }()
		for scanner.Scan() {
			line := scanner.Text()
			tag, rest, _ := strings.Cut(line, " ")
			switch {
			case strings.HasPrefix(rest, "LOGIN "):
				fmt.Fprintf(server, "%s OK [CAPABILITY IMAP4rev1 ID] logged in\r\n", tag)
			case strings.HasPrefix(rest, "CAPABILITY"):
				fmt.Fprintf(server, "* CAPABILITY IMAP4rev1 ID\r\n%s OK capabilities\r\n", tag)
			case strings.HasPrefix(rest, "ID "):
				id = strings.Contains(rest, "Sprout")
				fmt.Fprintf(server, "* ID NIL\r\n%s OK identified\r\n", tag)
			case strings.HasPrefix(rest, "EXAMINE ") && id:
				fmt.Fprintf(server, "* 1 EXISTS\r\n* OK [UIDVALIDITY 1] ids\r\n%s OK [READ-ONLY] selected\r\n", tag)
			case strings.HasPrefix(rest, "UID FETCH ") && id && strings.Contains(rest, "BODY.PEEK[]"):
				peek = true
				raw := "Subject: hello\r\n\r\nhello"
				fmt.Fprintf(server, "* 1 FETCH (UID 10 FLAGS () RFC822.SIZE %d BODY[]<0> {%d}\r\n%s)\r\n%s OK fetched\r\n", len(raw), len(raw), raw, tag)
			default:
				t.Error("unexpected IMAP operation")
				return
			}
		}
	}()
	c, e := LoginInbox(client, mailboxes[1], auth.Credential{Address: "test@163.com", Secret: "example-fake"})
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	if _, e = c.Select("INBOX", &imap.SelectOptions{ReadOnly: true}).Wait(); e != nil {
		t.Fatal(e)
	}
	msg, e := fetchDraft(c, 10, "test-pass", MaxSize)
	if e != nil || msg.Body != "hello" {
		t.Fatal(msg, e)
	}
	_ = c.Close()
	if !<-done {
		t.Fatal("missing ID or PEEK")
	}
}
func TestSMTPUnknownNeverResends(t *testing.T) {
	client, server := net.Pipe()
	_ = server.SetDeadline(time.Now().Add(4 * time.Second))
	done := make(chan int, 1)
	go func() {
		defer server.Close()
		_, _ = io.WriteString(server, "220 local ESMTP\r\n")
		scan := bufio.NewScanner(server)
		data := 0
		defer func() { done <- data }()
		for scan.Scan() {
			line := scan.Text()
			if data > 0 {
				if line == "." {
					return
				}
				continue
			}
			if line == "DATA" {
				data++
				io.WriteString(server, "354 send body\r\n")
			} else {
				io.WriteString(server, "250 ok\r\n")
			}
		}
	}()
	c := smtp.NewClient(client)
	defer c.Close()
	w, e := (&outgoingMail{From: "me@example.org", To: []string{"you@example.org"}, Subject: "test", Body: "hello"}).wire(false)
	if e != nil {
		t.Fatal(e)
	}
	e = sendMail(c, w)
	if !errors.Is(e, cc.ErrInvocationUnknown) || !errors.Is(e, cc.ErrMailUnknown) || <-done != 1 {
		t.Fatal("ambiguous send", e)
	}
}

func TestMailKnownRoles(t *testing.T) {
	for _, tc := range []struct{ variant, folder, role string }{
		{"qq", "已发送", "sent"}, {"163", "草稿箱", "drafts"}, {"126", "垃圾邮件", "junk"}, {"icloud", "Deleted Messages", "trash"}, {"gmail", "[Gmail]/All Mail", "all"}, {"gmail", "[Gmail]/垃圾邮件", "junk"}, {"qq", "项目/已删除", ""}, {"icloud", "Archive 2025", ""},
	} {
		if got := knownRole(tc.variant, tc.folder); got != tc.role {
			t.Fatal(tc, got)
		}
	}

}

func TestMailIdentityBinding(t *testing.T) {
	f := newMailFixture(t)
	id := MessageID(f.v, "项目", 93, 7)
	for _, v := range []auth.Credential{{Address: "other@qq.com", Variant: "qq", Revision: "one"}, {Address: f.v.Address, Variant: "qq", Revision: "two"}} {
		if _, err := parseMailID(v, id); !errors.Is(err, ErrStale) {
			t.Fatal("cross-account or stale ID", err)
		}
	}

}

func TestMailAttachmentCode(t *testing.T) {
	f := newMailFixture(t)
	if err := inspectAttachment(mailAttachment{data: []byte("验证码 123456")}, f.v.Secret); !errors.Is(err, cc.ErrResponseWithheld) {
		t.Fatal(err)
	}
}

func TestMailEncodedSize(t *testing.T) {
	f := newMailFixture(t)
	large := &outgoingMail{From: f.v.Address, Files: []mailAttachment{{Name: "large.bin", Type: "application/octet-stream", data: make([]byte, 19<<20)}}}
	if _, e := large.wire(false); !errors.Is(e, oversizedMail) {
		t.Fatal(e)
	}

}

func TestMailDraftFetchLimit(t *testing.T) {
	f := newMailFixture(t)
	f.SearchHits = "7 8"
	c, e := f.OpenInbox(t.Context(), mailboxes[0], f.v)
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	if _, e = selectMail(c, "INBOX", false); e != nil {
		t.Fatal(e)
	}
	if _, e = fetchDraft(c, 7, f.v.Secret, 32); !errors.Is(e, oversizedMail) {
		t.Fatal(e)
	}
	requireText(t, f.Trace(), "BODY.PEEK[]<0.33>")
}
func fixturePDF(jpg []byte) []byte {
	var out bytes.Buffer
	out.WriteString("%PDF-1.4\n")
	offsets := []int{}
	object := func(body string) {
		offsets = append(offsets, out.Len())
		fmt.Fprintf(&out, "%d 0 obj\n%s\nendobj\n", len(offsets), body)
	}
	object("<< /Type /Catalog /Pages 2 0 R >>")
	object("<< /Type /Pages /Kids [3 0 R] /Count 1 >>")
	object("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 100 100] /Resources << /XObject << /Photo 4 0 R >> >> /Contents 5 0 R >>")
	object(fmt.Sprintf("<< /Type /XObject /Subtype /Image /Width 1600 /Height 1600 /ColorSpace /DeviceGray /BitsPerComponent 8 /Filter /DCTDecode /Length %d >>\nstream\n%s\nendstream", len(jpg), jpg))
	stream := "q 100 0 0 100 0 0 cm /Photo Do Q"
	object(fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(stream), stream))
	pos := out.Len()
	out.WriteString("xref\n0 6\n0000000000 65535 f \n")
	for _, off := range offsets {
		fmt.Fprintf(&out, "%010d 00000 n \n", off)
	}
	fmt.Fprintf(&out, "trailer\n<< /Size 6 /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", pos)
	return out.Bytes()
}

func TestMailBinaryInspection(t *testing.T) {
	const secret = "fixture-only-test-secret"
	data := make([]byte, 3<<20)
	rng := rand.NewChaCha8([32]byte{})
	_, _ = rng.Read(data)
	img := image.NewGray(image.Rect(0, 0, 1600, 1600))
	copy(img.Pix, data)
	var jpg, archive bytes.Buffer
	if err := jpeg.Encode(&jpg, img, &jpeg.Options{Quality: 95}); err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(&archive)
	entry, err := zw.CreateHeader(&zip.FileHeader{Name: "file.bin", Method: zip.Store})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = entry.Write(data); err != nil {
		t.Fatal(err)
	}
	if err = zw.Close(); err != nil {
		t.Fatal(err)
	}
	for name, blob := range map[string][]byte{"noise.bin": data, "photo.jpg": jpg.Bytes(), "file.zip": archive.Bytes(), "file.pdf": fixturePDF(jpg.Bytes())} {
		t.Run(name, func(t *testing.T) {
			if e := inspectAttachment(mailAttachment{Name: name, data: blob}, secret); e != nil {
				t.Fatal(e)
			}
			if e := inspectAttachment(mailAttachment{Name: name, data: append(bytes.Clone(blob), secret...)}, secret); !errors.Is(e, cc.ErrResponseWithheld) {
				t.Fatal("secret", e)
			}
		})
	}
}
func requireText(t *testing.T, s string, parts ...string) {
	t.Helper()
	for _, part := range parts {
		if !strings.Contains(s, part) {
			t.Fatalf("missing %q in %q", part, s)
		}
	}
}
