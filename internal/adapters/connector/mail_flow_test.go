package connector

import (
	"bytes"
	"encoding/json"
	"errors"
	stdmail "net/mail"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/dearsprout/sprout/internal/adapters/connector/mail"
	"github.com/dearsprout/sprout/internal/adapters/connector/mail/testdata/mailserver"
	fileexec "github.com/dearsprout/sprout/internal/adapters/exec/files"
	cc "github.com/dearsprout/sprout/internal/capabilities/connector"
)

func requireText(t *testing.T, s string, parts ...string) {
	t.Helper()
	for _, part := range parts {
		if !strings.Contains(s, part) {
			t.Fatalf("missing %q in %q", part, s)
		}
	}
}

func TestMailFoldersAndChineseSearch(t *testing.T) {
	f := newMailFixture(t)
	out := f.must("folders", map[string]any{})
	requireText(t, out, `"name":"项目"`, `"total":5,"unread":2`, `"name":"Outbox","role":"sent"`, `"name":"Sent","role":""`, `"unresolved"`)
	requireText(t, f.Trace(), "RETURN (SPECIAL-USE)", "STATUS \"&mHl27g-\"")
	args := map[string]any{"query": "春天", "subject": "合同", "folder": "项目", "startDate": "2026-01-01", "endDate": "2026-01-20", "unread": true, "starred": true}
	out = f.must("search", args)
	requireText(t, out, f.id("项目"), `"total":1`)
	requireText(t, f.Trace(), `EXAMINE "&mHl27g-"`, "UID SEARCH CHARSET UTF-8", "春天", "合同", "UNSEEN", "FLAGGED", "21-Jan-2026")
	f.RejectCharset = true
	out = f.must("search", args)
	requireText(t, out, f.id("项目"), `"total":1`)
	requireText(t, f.Trace(), "BODYSTRUCTURE", "BODY.PEEK[1]")
	f = newMailFixture(t)
	f.Caps = "ENABLE UTF8=ACCEPT"
	f.must("search", map[string]any{"query": "项目", "from": "sender", "to": "someone"})
	requireText(t, f.Trace(), "ENABLE UTF8=ACCEPT", "项目", `FROM "sender"`, `TO "someone"`)
	if strings.Contains(f.Trace(), "CHARSET") {
		t.Fatal(f.Trace())
	}
}

func TestMailOpaqueIDsAndRead(t *testing.T) {
	f := newMailFixture(t)
	id := f.id("项目")
	out := f.must("read", map[string]any{"messageId": id})
	requireText(t, out, `"unread":true`, `"starred":true`, `"draft":false`, "春天的正文", `"subject":"合同"`, `"index":1,"name":"合同.bin","type":"application/octet-stream","size":6,"sizeApproximate":true`, "second@example.org", "third@example.org")
	if strings.Contains(f.Trace(), "STORE") || strings.Contains(f.Trace(), "SELECT") {
		t.Fatal(f.Trace())
	}
	requireText(t, f.Trace(), "BODY.PEEK[HEADER]", "BODY.PEEK[1]", `EXAMINE "&mHl27g-"`)
	f.Validity++
	if _, err := f.invoke("read", map[string]any{"messageId": id}); !errors.Is(err, mail.ErrStale) {
		t.Fatal(err)
	}
	f.Validity--
	f.Missing = true
	if _, err := f.invoke("read", map[string]any{"messageId": id}); !errors.Is(err, mail.ErrStale) {
		t.Fatal(err)
	}
}

func (f *mailFixture) workspace() string {
	f.t.Helper()
	root := f.t.TempDir()
	files, e := fileexec.Open(root, f.t.TempDir(), nil)
	if e != nil {
		f.t.Fatal(e)
	}
	f.t.Cleanup(func() { files.Close() })
	f.catalog.SetMailFiles(files)
	return root
}

func TestMailFileBoundaryAndApproval(t *testing.T) {
	f := newMailFixture(t)
	root := f.workspace()
	a := map[string]any{"messageId": f.id("INBOX"), "index": 1}
	var paths []string
	for _, name := range []string{"合同.bin", "合同 (2).bin"} {
		out := f.must("download_attachment", a)
		var saved struct {
			Path, Name string
			Size       int
		}
		if json.Unmarshal([]byte(out), &saved) != nil || saved.Name != name || saved.Size != 5 || saved.Path != filepath.Join(root, "workspace/your_files/mail", name) || strings.Contains(out, "AAEC") {
			t.Fatal(out)
		}
		paths = append(paths, saved.Path)
	}
	for _, path := range paths {
		data, e := os.ReadFile(path)
		if e != nil || !bytes.Equal(data, []byte{0, 1, 2, 3, 4}) {
			t.Fatal(e, data)
		}
	}
	if e := os.Symlink(paths[0], filepath.Join(root, "link")); e != nil {
		t.Fatal(e)
	}
	for _, name := range []string{"link", "../outside", "browser/img", "/private/secret"} {
		if _, e := f.invoke("send", map[string]any{"to": []string{"a@example.org"}, "subject": "test", "body": "ok", "attachments": []string{name}}); !errors.Is(e, cc.ErrInvalidInvocation) {
			t.Fatal(name, e)
		}
	}
	call := mailCall("send", map[string]any{"to": []string{"a@example.org"}, "cc": []string{"b@example.org"}, "bcc": []string{"c@example.org"}, "subject": "附件", "body": "内容", "attachments": paths[:1]})
	plan, e := f.catalog.PrepareInvocation(t.Context(), "mail", call)
	if e != nil {
		t.Fatal(e)
	}
	requireText(t, plan.Summary, f.v.Address, "a@example.org", "b@example.org", "c@example.org", "合同.bin", "5 字节", "内容")
	if e = os.WriteFile(paths[0], []byte("other"), 0600); e != nil {
		t.Fatal(e)
	}
	if _, e = f.catalog.InvokeApproved(t.Context(), "mail", call, plan.Digest); !errors.Is(e, cc.ErrPermissionDenied) || len(f.Deliveries) != 0 {
		t.Fatal(e)
	}
	f.Raw = strings.Replace(f.Raw, "AAECAwQ=", "AAECAw!", 1)
	if _, e = f.invoke("download_attachment", a); !errors.Is(e, mail.ErrFormat) {
		t.Fatal(e)
	}
	if rows, _ := os.ReadDir(filepath.Dir(paths[0])); len(rows) != 2 {
		t.Fatalf("unexpected files: %v", rows)
	}

}

func TestMailReplyAllAndForward(t *testing.T) {
	f := newMailFixture(t)
	f.AutoSent = true
	a := map[string]any{"messageId": f.id("INBOX"), "body": "回复"}
	plan, e := f.catalog.PrepareInvocation(t.Context(), "mail", mailCall("reply_all", a))
	if e != nil {
		t.Fatal(e)
	}
	requireText(t, plan.Summary, "收件人：reply@example.org, second@example.org", "抄送：third@example.org", "> 春天的正文")
	out := f.must("reply_all", a)
	requireText(t, out, `"sent":true`, `"sentCopy":"existing"`)
	if len(f.Deliveries) != 1 || len(f.Appends) != 0 || len(f.Rcpts) != 3 {
		t.Fatal(f.Trace())
	}
	msg, e := stdmail.ReadMessage(strings.NewReader(f.Deliveries[0]))
	if e != nil {
		t.Fatal(e)
	}
	if msg.Header.Get("References") != "<root@example.org> <parent@example.org> <last@example.org>" || msg.Header.Get("In-Reply-To") != "<last@example.org>" {
		t.Fatal(msg.Header)
	}
	requireText(t, f.Trace(), msg.Header.Get("Message-ID"))
	f = newMailFixture(t)
	a["to"] = []string{"destination@example.org"}
	a["bcc"] = []string{"blind@example.org"}
	call := mailCall("forward", a)
	plan, e = f.catalog.PrepareInvocation(t.Context(), "mail", call)
	if e != nil {
		t.Fatal(e)
	}
	requireText(t, plan.Summary, "原信附件 · 合同.bin（5 字节）", "blind@example.org", "春天的正文")
	out = f.must("forward", a)
	requireText(t, out, `"sentCopy":"appended"`)
	if len(f.Deliveries) != 1 || len(f.Appends) != 1 || len(f.Rcpts) != 2 {
		t.Fatal(f.Trace())
	}
	for _, raw := range []string{f.Deliveries[0], f.Appends[0]} {
		if strings.Contains(raw, "blind@example.org") || strings.Contains(strings.ToLower(raw), "bcc:") {
			t.Fatal("bcc leaked")
		}
		var m mail.Received
		if e = m.Parse(strings.NewReader(raw), f.v.Secret); e != nil || len(m.Files) != 1 || m.Files[0].Name != "合同.bin" || !bytes.Equal(m.Files[0].Bytes(), []byte{0, 1, 2, 3, 4}) {
			t.Fatal(e, raw)
		}
		requireText(t, m.Body, "春天的正文")
	}
	requireText(t, f.Trace(), "RCPT TO:<blind@example.org>")
}

func TestMailDraftLifecycle(t *testing.T) {
	f := newMailFixture(t)
	f.Raw, f.Flags = mailserver.Draft, "\\Draft \\Flagged"
	out := f.must("create_draft", map[string]any{"subject": "一封新草稿", "bcc": []string{"hidden@example.org"}})
	requireText(t, out, `"saved":true`, mail.MessageID(f.v, "Drafts", 93, 8))
	requireText(t, f.Appends[0], "Bcc: hidden@example.org")
	a := map[string]any{"messageId": f.id("Drafts"), "body": "改过的正文"}
	out = f.must("update_draft", a)
	trace := f.Trace()
	if strings.LastIndex(trace, "APPEND ") >= strings.Index(trace, "UID MOVE 7") || len(f.Appends) != 2 {
		t.Fatal(out, trace)
	}
	requireText(t, trace, `\Draft`, `\Flagged`, `UID MOVE 7 "Bin"`)
	requireText(t, f.Appends[1], "Subject: draft", "Bcc: blind@example.org", "Cc: two@example.org", "AAECAwQ=")
	f = newMailFixture(t)
	f.Raw, f.Flags = mailserver.Draft, "\\Draft"
	f.FailAppend = true
	if _, e := f.invoke("update_draft", a); e == nil || strings.Contains(f.Trace(), "UID MOVE") {
		t.Fatal(e, f.Trace())
	}
	f.FailAppend = false
	f.Raw = strings.Replace(mailserver.Draft, "text/plain", "text/html", 1)
	if _, e := f.invoke("update_draft", a); e == nil || !strings.Contains(e.Error(), "HTML") {
		t.Fatal(e)
	}
	f.Flags = ""
	if _, e := f.invoke("delete_draft", map[string]any{"messageId": f.id("Drafts")}); !errors.Is(e, mail.ErrNotDraft) {
		t.Fatal(e)
	}
	if _, e := f.invoke("update_draft", a); !errors.Is(e, mail.ErrNotDraft) {
		t.Fatal(e)
	}
}

func TestMailDraftChangeAndConfirmedDelivery(t *testing.T) {
	f := newMailFixture(t)
	f.Raw, f.Flags = mailserver.Draft, "\\Draft"
	a := map[string]any{"messageId": f.id("Drafts")}
	call := mailCall("send_draft", a)
	plan, e := f.catalog.PrepareInvocation(t.Context(), "mail", call)
	if e != nil || plan.Method != "mail.send" || plan.Mode != "ask" {
		t.Fatal(e, plan)
	}
	requireText(t, plan.Summary, "one@example.org", "two@example.org", "blind@example.org", "合同.bin", "春天的正文", "draft")
	for _, edit := range [][2]string{{"blind", "other"}, {"AAECAwQ=", "BAECAwQ="}, {"春天", "冬天"}} {
		f.Raw = strings.Replace(mailserver.Draft, edit[0], edit[1], 1)
		if _, e = f.catalog.InvokeApproved(t.Context(), "mail", call, plan.Digest); !errors.Is(e, cc.ErrPermissionDenied) || len(f.Deliveries) != 0 {
			t.Fatal(edit, e)
		}
	}
	f.Raw = mailserver.Draft
	f.FailSearch = true
	out := f.must("send_draft", a)
	requireText(t, out, `"sent":true`, "不要重发")
	if len(f.Deliveries) != 1 || len(f.Appends) != 0 || strings.Contains(f.Deliveries[0], "blind") || strings.Index(f.Trace(), "UID MOVE") < strings.Index(f.Trace(), "DATA") {
		t.Fatal(f.Trace())
	}
	requireText(t, f.Trace(), "RCPT TO:<blind@example.org>")
}

func TestMailBatchMoveSafety(t *testing.T) {
	for _, tc := range []struct {
		caps     string
		reject   bool
		expected string
	}{
		{"MOVE", false, `UID MOVE 7:8 "Archive"`}, {"UIDPLUS", false, "UID EXPUNGE 7:8"}, {"UIDPLUS", true, "UID COPY 7:8"}, {"ID", false, ""},
	} {
		f := newMailFixture(t)
		f.Caps, f.FailCopy = tc.caps, tc.reject
		a := map[string]any{"messageIds": []string{f.id("INBOX"), mail.MessageID(f.v, "INBOX", 93, 8)}}
		_, e := f.invoke("archive", a)
		trace := f.Trace()
		requireText(t, trace, tc.expected)
		if (e != nil) != (tc.caps == "ID" || tc.reject) || strings.Contains(trace, "\nEXPUNGE") || (tc.reject || tc.caps == "ID") && strings.Contains(trace, "UID STORE") || tc.caps == "ID" && strings.Contains(trace, "UID COPY") {
			t.Fatal(e, trace)
		}
		if tc.caps == "UIDPLUS" && !tc.reject {
			pos := []int{strings.Index(trace, "UID COPY"), strings.Index(trace, "UID STORE"), strings.Index(trace, "UID EXPUNGE")}
			if pos[0] < 0 || !slices.IsSorted(pos) {
				t.Fatal(trace)
			}
		}
	}
	f := newMailFixture(t)
	a := map[string]any{"messageIds": []string{f.id("INBOX")}, "destination": "Bin"}
	if _, e := f.invoke("move", a); e == nil || strings.Contains(f.Trace(), "UID MOVE") {
		t.Fatal(e, f.Trace())
	}
	delete(a, "destination")
	f.DropStore = true
	if _, e := f.invoke("star", a); !errors.Is(e, cc.ErrInvocationUnknown) || strings.Count(f.Trace(), "UID STORE") != 1 {
		t.Fatal(e, f.Trace())
	}
	a["messageIds"] = []string{f.id("INBOX"), f.id("Drafts")}
	if _, e := f.invoke("mark_read", a); !errors.Is(e, mail.ErrStale) {
		t.Fatal(e)
	}
}

func TestMailSizeAndBackground(t *testing.T) {
	f := newMailFixture(t)
	cmds, e := f.catalog.Commands(t.Context(), "mail")
	if e != nil || len(cmds) != 21 {
		t.Fatal(e, len(cmds))
	}
	for _, cmd := range cmds {
		read := slices.Contains([]string{"folders", "list", "search", "read", "download_attachment"}, cmd.Name)
		if cmd.BackgroundRead != read || read != (cmd.Method == "mail.read") || !read && cmd.Permission != "ask" {
			t.Fatal(cmd)
		}
		if !read {
			if _, e = f.catalog.PrepareInvocation(t.Context(), "mail", cc.Invocation{Command: cmd.Name}); !errors.Is(e, cc.ErrPermissionDenied) {
				t.Fatal(cmd, e)
			}
		}
	}
}

func TestMailSendAndSentCopyDelay(t *testing.T) {
	for _, delayed := range []bool{true, false} {
		f := newMailFixture(t)
		f.DelayedSent = delayed
		f.FailAppend = !delayed
		root := f.workspace()
		if err := os.WriteFile(filepath.Join(root, "附件.txt"), []byte("内容"), 0600); err != nil {
			t.Fatal(err)
		}
		out := f.must("send", map[string]any{"to": []string{"a@example.org"}, "cc": []string{"b@example.org"}, "bcc": []string{"hidden@example.org"}, "subject": "中文", "body": "测试", "attachments": []string{"附件.txt"}})
		requireText(t, out, `"sent":true`)
		if len(f.Deliveries) != 1 || len(f.Rcpts) != 3 || strings.Contains(f.Deliveries[0], "hidden@example.org") {
			t.Fatal(f.Trace())
		}
		if delayed {
			requireText(t, out, `"sentCopy":"existing"`)
			if len(f.Appends) != 0 {
				t.Fatal("duplicated auto-save")
			}
		} else {
			requireText(t, out, "不要重发")
			if len(f.Appends) != 1 {
				t.Fatal("retried APPEND")
			}
		}
	}
}

func TestMailReplyFallbackAndSourceBinding(t *testing.T) {
	f := newMailFixture(t)
	f.Raw = strings.Replace(mailserver.Sample, "Reply-To: reply@example.org\r\n", "", 1)
	a := mailCall("reply", map[string]any{"messageId": f.id("INBOX"), "body": "收到"})
	plan, e := f.catalog.PrepareInvocation(t.Context(), "mail", a)
	if e != nil {
		t.Fatal(e)
	}
	requireText(t, plan.Summary, "收件人：first@example.org")
	f.Raw = mailserver.Sample
	if _, e = f.catalog.InvokeApproved(t.Context(), "mail", a, plan.Digest); !errors.Is(e, cc.ErrPermissionDenied) || len(f.Deliveries) != 0 {
		t.Fatal(e)
	}
}

func TestMailMovesAndFlags(t *testing.T) {
	f := newMailFixture(t)
	a := map[string]any{"messageIds": []string{f.id("INBOX")}}
	for _, cmd := range []string{"mark_read", "mark_unread", "star", "unstar", "trash"} {
		f.must(cmd, a)
	}
	a["destination"] = "项目"
	f.must("move", a)
	f.must("copy", a)
	requireText(t, f.Trace(), `+FLAGS.SILENT (\Seen)`, `-FLAGS.SILENT (\Seen)`, `+FLAGS.SILENT (\Flagged)`, `-FLAGS.SILENT (\Flagged)`, `UID MOVE 7 "Bin"`, `UID MOVE 7 "&mHl27g-"`, `UID COPY 7 "&mHl27g-"`)
	f.Flags = "\\Draft"
	f.must("delete_draft", map[string]any{"messageId": f.id("Drafts")})
	if strings.Count(f.Trace(), `UID MOVE 7 "Bin"`) != 2 {
		t.Fatal(f.Trace())
	}
}

func TestMailListPaginationAndLimits(t *testing.T) {
	f := newMailFixture(t)
	f.SearchHits = "7 8"
	first := f.must("list", map[string]any{"limit": 1, "starred": false, "unread": false})
	requireText(t, first, `"nextOffset":1`, `"total":2`, mail.MessageID(f.v, "INBOX", 93, 8))
	requireText(t, f.Trace(), "UNFLAGGED", "SEEN")
	last := f.must("list", map[string]any{"limit": 1, "offset": 1})
	requireText(t, last, f.id("INBOX"))
	if strings.Contains(last, "nextOffset") {
		t.Fatal(last)
	}

}

func TestMailProtectedAttachmentNeverPublished(t *testing.T) {
	f := newMailFixture(t)
	root := f.workspace()
	f.Raw = strings.Replace(mailserver.Sample, "春天的正文", "验证码 123456", 1)
	if _, e := f.invoke("read", map[string]any{"messageId": f.id("INBOX")}); !errors.Is(e, cc.ErrResponseWithheld) {
		t.Fatal(e)
	}
	f.Raw = strings.Replace(mailserver.Sample, "base64\r\n\r\nAAECAwQ=", "8bit\r\n\r\n"+f.v.Secret, 1)
	if _, e := f.invoke("download_attachment", map[string]any{"messageId": f.id("INBOX"), "index": 1}); !errors.Is(e, cc.ErrResponseWithheld) {
		t.Fatal(e)
	}
	if _, e := os.Stat(filepath.Join(root, "workspace/your_files/mail")); !os.IsNotExist(e) {
		t.Fatal("protected data published", e)
	}
}
