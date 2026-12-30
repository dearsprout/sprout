package connector

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/connector/mail"
	"github.com/dearsprout/sprout/internal/adapters/connector/mail/testdata/mailserver"
	cc "github.com/dearsprout/sprout/internal/capabilities/connector"
	"golang.org/x/text/encoding/simplifiedchinese"
)

func fixtureText(body, charset string) mailserver.Message {
	params := "NIL"
	if charset != "" {
		params = fmt.Sprintf(`("charset" "%s")`, charset)
	}
	return mailserver.Message{Raw: "From: first@example.org\r\nSubject: 合同\r\n\r\n" + body, Structure: fmt.Sprintf(`("TEXT" "PLAIN" %s NIL NIL "8bit" %d 1)`, params, len(body)), Parts: map[string]string{"1": body}}
}

func TestMailLargeSections(t *testing.T) {
	f := newMailFixture(t)
	f.workspace()
	large := strings.Repeat("x", mail.MaxSize+1)
	f.Messages = map[int]mailserver.Message{7: {
		Raw:       strings.Replace(f.Raw, "--parts--", "--parts\r\nContent-Type: application/zip\r\n\r\n"+large+"\r\n--parts--", 1),
		Structure: fmt.Sprintf(`((("TEXT" "PLAIN" NIL NIL NIL "8bit" 6 1)("IMAGE" "PNG" ("name" "one.png") NIL NIL "base64" 4 NIL ("inline" NIL)) "RELATED")("APPLICATION" "ZIP" NIL NIL NIL "binary" %d NIL ("attachment" ("filename" "two.zip"))) "MIXED")`, len(large)),
		Parts:     map[string]string{"1.1": "正文", "1.2": "YWJj", "2": large},
	}}
	args := map[string]any{"messageId": f.id("INBOX")}
	out := f.must("read", args)
	requireText(t, out, "正文", `"index":1,"name":"one.png"`, `"index":2,"name":"two.zip"`)
	requireText(t, f.Trace(), "BODYSTRUCTURE", "BODY.PEEK[HEADER]", "BODY.PEEK[1.1]")
	if strings.Contains(f.Trace(), "BODY.PEEK[1.2]") {
		t.Fatal(f.Trace())
	}
	args["index"] = 1
	requireText(t, f.must("download_attachment", args), `"size":3`, "one.png")
	if strings.Count(f.Trace(), "BODY.PEEK[1.1]") != 1 || strings.Contains(f.Trace(), "BODY.PEEK[]") || strings.Contains(f.Trace(), "BODY.PEEK[2]") {
		t.Fatal(f.Trace())
	}
	args["index"] = 2
	if _, err := f.invoke("download_attachment", args); err == nil || !strings.Contains(err.Error(), "25 MiB") {
		t.Fatal(err)
	}
	if _, err := f.catalog.PrepareInvocation(t.Context(), "mail", mailCall("reply", map[string]any{"messageId": f.id("INBOX"), "body": "收到"})); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(f.Trace(), "BODY.PEEK[2]") || strings.Contains(f.Trace(), "BODY.PEEK[]") || strings.Count(f.Trace(), "BODY.PEEK[1.2]") != 1 {
		t.Fatal(f.Trace())
	}
}

func TestMailTolerantReadStrictRecipients(t *testing.T) {
	gbk, _ := simplifiedchinese.GBK.NewEncoder().String("春天的正文")
	for _, cs := range []string{"", "utf-8", "x-unknown"} {
		t.Run("charset-"+cs, func(t *testing.T) {
			f := newMailFixture(t)
			m := fixtureText(gbk, cs)
			m.Raw = "From: 无法识别\r\nTo: undisclosed-recipients:;\r\nSubject: " + gbk + "\r\nContent-Type: text/plain; charset=" + cs + "; charset=bad\r\n\r\n" + gbk
			f.Messages = map[int]mailserver.Message{7: m}
			args := map[string]any{"messageId": f.id("INBOX")}
			requireText(t, f.must("read", args), `"subject":"春天的正文"`, `"body":"春天的正文"`, "无法识别", "undisclosed-recipients")
			args["body"] = "回复"
			if _, err := f.invoke("reply_all", args); err == nil || len(f.Deliveries) != 0 {
				t.Fatal("guessed address", err)
			}
		})
	}
	f := newMailFixture(t)
	f.Raw = strings.Replace(mailserver.Draft, "one@example.org", "bad address", 1)
	f.Flags = "\\Draft"
	if _, err := f.invoke("send_draft", map[string]any{"messageId": f.id("Drafts")}); err == nil || len(f.Deliveries) != 0 {
		t.Fatal("guessed draft address", err)
	}
}

func TestMailBadPartIsolation(t *testing.T) {
	f := newMailFixture(t)
	m := mailserver.Message{
		Raw:       strings.Replace(f.Raw, "boundary=parts", "boundary=parts; name=中文 文件; name=重复", 1),
		Structure: `(("TEXT" "PLAIN" NIL NIL NIL "base64" 4 1)("TEXT" "HTML" NIL NIL NIL "8bit" 13 1)("APPLICATION" "PDF" NIL NIL NIL "8bit" 3 NIL ("attachment" ("filename" "../中文 文件.pdf" "filename" "../中文 文件.pdf"))) "MIXED")`,
		Parts:     map[string]string{"1": "a?==", "2": "<p>正文</p>", "3": "pdf"},
	}
	f.Messages = map[int]mailserver.Message{7: m}
	args := map[string]any{"messageId": f.id("INBOX")}
	requireText(t, f.must("read", args), "正文", "中文 文件.pdf", "warning")
	m.Parts["2"] = "<p>验证码 123456</p>"
	m.Structure = strings.Replace(m.Structure, "13 1", fmt.Sprintf("%d 1", len(m.Parts["2"])), 1)
	f.Messages[7] = m
	if _, err := f.invoke("read", args); !errors.Is(err, cc.ErrResponseWithheld) {
		t.Fatal(err)
	}
	m.Structure = `("TEXT" "PLAIN" NIL NIL NIL "base64" 4 1)`
	f.Messages[7] = m
	if _, err := f.invoke("read", args); err == nil || !strings.Contains(err.Error(), "格式") || strings.Contains(err.Error(), "凭据") {
		t.Fatal(err)
	}
}

func fixtureHits(n int) string {
	ids := make([]string, n)
	for i := range ids {
		ids[i] = strconv.Itoa(i + 1)
	}
	return strings.Join(ids, " ")
}

func TestMailChineseFallback(t *testing.T) {
	t.Run("headers", func(t *testing.T) {
		f := newMailFixture(t)
		f.RejectCharset = true
		f.SearchHits = fixtureHits(2001)
		out := f.must("search", map[string]any{"subject": "合同", "from": "小王", "to": "me@qq.com", "limit": 1})
		requireText(t, out, `"total":2000`, `"partial":true`, "最近 2000 封", "缩小日期范围")
		trace := f.Trace()
		if strings.Contains(trace, "BODY") || strings.Count(trace, "ENVELOPE") != 20 {
			t.Fatal("expected batched envelope only", trace)
		}
	})
	t.Run("skip", func(t *testing.T) {
		f := newMailFixture(t)
		f.RejectCharset = true
		f.SearchHits = "5 6 7 8 9"
		bad := fixtureText("???", "")
		bad.Structure = strings.Replace(bad.Structure, "8bit", "base64", 1)
		f.Messages = map[int]mailserver.Message{9: {Subject: "验证码 123456"}, 8: fixtureText("验证码 654321", ""), 6: bad, 5: {Subject: "春天"}}
		out := f.must("search", map[string]any{"query": "春天"})
		requireText(t, out, `"total":2`, `"skipped":3`, f.id("INBOX"), "跳过")
		if strings.Contains(f.Trace(), "BODY.PEEK[]") || strings.Contains(f.Trace(), "BODY.PEEK[2]") || strings.Count(f.Trace(), "BODY.PEEK[1]") != 3 {
			t.Fatal(f.Trace())
		}
	})
	t.Run("recent", func(t *testing.T) {
		f := newMailFixture(t)
		f.RejectCharset = true
		f.SearchHits = fixtureHits(101)
		out := f.must("search", map[string]any{"query": "合同"})
		requireText(t, out, `"total":100`, "最近 100 封", "更早", "缩小日期范围")
		if strings.Contains(f.Trace(), "BODY.PEEK") {
			t.Fatal(f.Trace())
		}
	})
	t.Run("timeout", func(t *testing.T) {
		f := newMailFixture(t)
		f.RejectCharset = true
		f.SearchHits = "7 8"
		f.Messages = map[int]mailserver.Message{8: {Subject: "春天"}}
		f.StallPart = "1"
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		defer cancel()
		in := mailCall("search", map[string]any{"query": "春天"})
		plan, e := f.catalog.PrepareInvocation(ctx, "mail", in)
		if e != nil {
			t.Fatal(e)
		}
		out, e := f.catalog.InvokeApproved(ctx, "mail", in, plan.Digest)
		if e != nil || ctx.Err() != nil {
			t.Fatal(e, ctx.Err())
		}
		requireText(t, string(out), `"total":1`, "时间", `"partial":true`)
	})
}

func TestMailCredentialRows(t *testing.T) {
	f := newMailFixture(t)
	f.SearchHits = "7 8 9 10"
	f.Messages = map[int]mailserver.Message{10: {Subject: "验证码"}, 9: {Subject: "123456"}, 8: {Subject: f.v.Secret}, 7: {Subject: "验证码 654321"}}
	out := f.must("list", map[string]any{})
	requireText(t, out, `"subject":"验证码"`, `"subject":"123456"`)
	if strings.Count(out, `"withheld":true`) != 2 || strings.Contains(out, f.v.Secret) {
		t.Fatal(out)
	}
	f.Boxes = []string{`() "/" "OTP"`, `() "/" "123456"`}
	requireText(t, f.must("folders", map[string]any{}), `"name":"OTP"`, `"name":"123456"`)
	f.Boxes = append(f.Boxes, `() "/" "OTP:654321"`, `() "/" "`+f.v.Secret+`"`)
	out = f.must("folders", map[string]any{})
	requireText(t, out, "INBOX", "123456")
	if strings.Count(out, `"withheld":true`) != 2 || strings.Contains(out, f.v.Secret) || strings.Contains(out, "654321") {
		t.Fatal(out)
	}
}

func TestMailFiftyRecipients(t *testing.T) {
	f := newMailFixture(t)
	f.AutoSent = true
	addresses := make([]string, 51)
	for i := range addresses {
		addresses[i] = fmt.Sprintf("user%d@example.org", i)
	}
	args := map[string]any{"to": addresses[:20], "cc": addresses[20:40], "bcc": addresses[40:50], "subject": "主题", "body": "内容"}
	f.must("send", args)
	if len(f.Rcpts) != 50 || strings.Contains(f.Deliveries[0], addresses[49]) {
		t.Fatal("wrong recipients")
	}
	args["bcc"] = addresses[40:]
	for _, cmd := range []string{"send", "create_draft"} {
		if _, err := f.invoke(cmd, args); !errors.Is(err, cc.ErrInvalidInvocation) || !strings.Contains(err.Error(), "50") {
			t.Fatal(err)
		}
	}
	for _, n := range []int{49, 50} {
		f.Raw = "From: first@example.org\r\nTo: " + strings.Join(addresses[:n], ", ") + "\r\n" + mailserver.Parts
		_, err := f.catalog.PrepareInvocation(t.Context(), "mail", mailCall("reply_all", map[string]any{"messageId": f.id("INBOX"), "body": "收到"}))
		if (n == 49 && err != nil) || (n == 50 && !errors.Is(err, cc.ErrInvalidInvocation)) {
			t.Fatal(n, err)
		}
	}
}

func TestMailSentCopyPolicy(t *testing.T) {
	for _, name := range []string{"gmail", "late", "timeout", "stalled"} {
		t.Run(name, func(t *testing.T) {
			f := newMailFixture(t)
			if name == "gmail" {
				f.v.Variant = "gmail"
				f.v.Address = "me@gmail.com"
				if e := f.catalog.provider("mail").File.Save(f.v); e != nil {
					t.Fatal(e)
				}
			} else if name == "late" {
				f.SentAtSearch = 4
			}
			ctx, cancel := context.WithTimeout(t.Context(), 9*time.Second)
			defer cancel()
			if name == "timeout" {
				var stop context.CancelFunc
				ctx, stop = context.WithTimeout(ctx, time.Second)
				defer stop()
			}
			if name == "stalled" {
				f.StallSearch = true
				var stop context.CancelFunc
				ctx, stop = context.WithTimeout(ctx, 2*time.Second)
				defer stop()
			}
			in := mailCall("send", map[string]any{"to": []string{"a@example.org"}, "subject": "主题", "body": "正文"})
			plan, e := f.catalog.PrepareInvocation(ctx, "mail", in)
			if e != nil {
				t.Fatal(e)
			}
			raw, e := f.catalog.InvokeApproved(ctx, "mail", in, plan.Digest)
			if e != nil || ctx.Err() != nil || len(f.Appends) > 0 || len(f.Deliveries) != 1 {
				t.Fatal(e, f.Trace())
			}
			requireText(t, string(raw), `"sent":true`)
			switch name {
			case "gmail":
				requireText(t, string(raw), `"sentCopy":"provider"`)
				if strings.Contains(f.Trace(), "UID SEARCH") {
					t.Fatal(f.Trace())
				}
			case "late":
				requireText(t, string(raw), `"sentCopy":"existing"`)
			case "timeout", "stalled":
				requireText(t, string(raw), "不要重发")
			}
		})
	}
}

// Embed an actual JPEG as a PDF image object, with byte offsets and xref.
func TestMailBinaryTransfer(t *testing.T) {
	// Binary bytes can happen to contain what looks like a verification code.
	var sample bytes.Buffer
	writer := zip.NewWriter(&sample)
	if err := writer.SetComment("OTP: 123456"); err != nil {
		t.Fatal(err)
	}
	if _, err := writer.Create("a"); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	t.Run("download", func(t *testing.T) {
		f := newMailFixture(t)
		f.workspace()
		encoded := base64.StdEncoding.EncodeToString(sample.Bytes())
		f.Messages = map[int]mailserver.Message{7: {
			Raw:       strings.Replace(mailserver.Sample, "AAECAwQ=", encoded, 1),
			Structure: fmt.Sprintf(`("application" "zip" ("name" "data.zip") NIL NIL "base64" %d)`, len(encoded)), Parts: map[string]string{"1": encoded},
		}}
		out := f.must("download_attachment", map[string]any{"messageId": f.id("INBOX"), "index": 1})
		var saved struct{ Path string }
		if err := json.Unmarshal([]byte(out), &saved); err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(saved.Path)
		if err != nil || !bytes.Equal(b, sample.Bytes()) {
			t.Fatal(err)
		}
	})
	t.Run("upload", func(t *testing.T) {
		f := newMailFixture(t)
		root := f.workspace()
		f.AutoSent = true
		args := map[string]any{"to": []string{"a@example.org"}, "subject": "主题", "body": "正文", "attachments": []string{"sample.zip"}}
		path := filepath.Join(root, "sample.zip")
		if err := os.WriteFile(path, sample.Bytes(), 0600); err != nil {
			t.Fatal(err)
		}
		f.must("send", args)
		for _, tc := range []struct{ name, data string }{{"sample.zip", sample.String() + f.v.Secret}, {"otp.txt", "验证码 123456"}, {"reset.html", "https://example.org/reset-password?token=abc1234567890"}} {
			if err := os.WriteFile(filepath.Join(root, tc.name), []byte(tc.data), 0600); err != nil {
				t.Fatal(err)
			}
			args["attachments"] = []string{tc.name}
			if _, e := f.invoke("send", args); !errors.Is(e, cc.ErrResponseWithheld) {
				t.Fatal(tc.name, e)
			}
		}
	})
}

func TestMailNestedForwardOrderAndBinding(t *testing.T) {
	f := newMailFixture(t)
	f.workspace()
	f.AutoSent = true
	m := mailserver.Message{
		Structure: `((("TEXT" "PLAIN" NIL NIL NIL "8bit" 6 1)("IMAGE" "PNG" ("name" "one.png") NIL NIL "base64" 4 NIL ("inline" NIL)) "RELATED")("TEXT" "PLAIN" NIL NIL NIL "8bit" 3 1 NIL ("attachment" ("filename" "two.txt"))) "MIXED")`,
		Parts:     map[string]string{"1.1": "正文", "1.2": "YWJj", "2": "def"},
	}
	f.Messages = map[int]mailserver.Message{7: m}
	id := f.id("INBOX")
	out := f.must("read", map[string]any{"messageId": id})
	requireText(t, out, `"index":1,"name":"one.png"`, `"index":2,"name":"two.txt"`)
	if strings.Contains(out, "def") {
		t.Fatal("text attachment merged into body")
	}
	requireText(t, f.must("download_attachment", map[string]any{"messageId": id, "index": 2}), "two.txt", `"size":3`)
	args := map[string]any{"messageId": id, "to": []string{"a@example.org"}}
	call := mailCall("forward", args)
	plan, err := f.catalog.PrepareInvocation(t.Context(), "mail", call)
	if err != nil {
		t.Fatal(err)
	}
	requireText(t, plan.Summary, "原信附件 · one.png（3 字节）\n原信附件 · two.txt（3 字节）")
	m.Parts["2"] = "xyz"
	if _, err = f.catalog.InvokeApproved(t.Context(), "mail", call, plan.Digest); !errors.Is(err, cc.ErrPermissionDenied) || len(f.Deliveries) != 0 {
		t.Fatal("changed attachment sent", err)
	}
	m.Parts["2"] = "def"
	f.must("forward", args)
	var sent mail.Received
	if err = sent.Parse(strings.NewReader(f.Deliveries[0]), f.v.Secret); err != nil || len(sent.Files) != 2 || string(sent.Files[0].Bytes()) != "abc" || string(sent.Files[1].Bytes()) != "def" {
		t.Fatal(err, sent.Files)
	}
}

func TestMailTextAndBrokenAttachment(t *testing.T) {
	f := newMailFixture(t)
	root := f.workspace()
	for _, body := range []string{"验证码 123456", "https://example.org/verify/abc1234567890", f.v.Secret} {
		m := fixtureText(body, "")
		m.Structure = strings.TrimSuffix(m.Structure, ")") + ` NIL ("attachment" ("filename" "notice.txt")))`
		f.Messages = map[int]mailserver.Message{7: m}
		if _, e := f.invoke("download_attachment", map[string]any{"messageId": f.id("INBOX"), "index": 1}); !errors.Is(e, cc.ErrResponseWithheld) {
			t.Fatal(e)
		}
	}
	// A broken attachment must not prevent access to the body, and must not
	// be written to disk when its declared and actual lengths differ.
	f.Messages = map[int]mailserver.Message{7: {
		Structure: `(("text" "plain" NIL NIL NIL "8bit" 6 1)("application" "zip" NIL NIL NIL "binary" 16) "mixed")`,
		Parts:     map[string]string{"1": "正文", "2": "short"},
	}}
	requireText(t, f.must("read", map[string]any{"messageId": f.id("INBOX")}), "正文")
	if _, err := f.invoke("download_attachment", map[string]any{"messageId": f.id("INBOX"), "index": 1}); !errors.Is(err, mail.ErrFormat) {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "workspace/your_files/mail")); !os.IsNotExist(err) {
		t.Fatal("published invalid attachment", err)
	}
}

func TestMailBodySizeMismatch(t *testing.T) {
	f := newMailFixture(t)
	for _, declared := range []int{1, 600} {
		f.Messages = map[int]mailserver.Message{7: {
			Structure: fmt.Sprintf(`("text" "plain" NIL NIL NIL "8bit" %d 1)`, declared),
			Parts:     map[string]string{"1": "正文内容"},
		}}
		requireText(t, f.must("read", map[string]any{"messageId": f.id("INBOX")}), "正文内容")
	}
}

func TestMailDownloadDecodedLimit(t *testing.T) {
	f := newMailFixture(t)
	f.workspace()
	// A base64 part larger than 25 MiB on the wire is below the decoded limit.
	const size = 26 << 20
	f.Messages = map[int]mailserver.Message{7: {
		Structure: fmt.Sprintf(`("application" "octet-stream" ("name" "big.bin") NIL NIL "base64" %d)`, size),
		Parts:     map[string]string{"1": strings.Repeat("A", size)},
	}}
	out := f.must("download_attachment", map[string]any{"messageId": f.id("INBOX"), "index": 1})
	requireText(t, out, fmt.Sprintf(`"size":%d`, size*3/4))
}
