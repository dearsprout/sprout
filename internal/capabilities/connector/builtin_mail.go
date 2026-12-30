package connector

import (
	"encoding/json"
	"errors"
	"net/mail"
	"regexp"
	"strings"
	"time"
	"unicode"
)

var ErrMailOperationUnknown = errors.New("邮箱操作结果未知，请先核对原文件夹和目标文件夹，不要自动重试。")

type MailDraft struct {
	To, Cc, Bcc   []string
	Subject, Body string
	Attachments   []string
}

type MailAddress string

func (address MailAddress) Valid() bool {
	s := string(address)
	a, err := mail.ParseAddress(s)
	return err == nil && a.Name == "" && a.Address == s && validLine(s, 254) && strings.IndexFunc(s, func(r rune) bool { return r > 126 || r <= 32 }) < 0
}

const (
	MaxMailRecipients = 50
	mailListFields    = "folder unread starred offset limit"
	mailDraftFields   = "to cc bcc subject body attachments"
	mailIDHelp        = "请重新查询并原样使用返回的 messageId"
	mailBatchHelp     = "messageIds 请填同一文件夹的 1–20 个不同邮件标识，移动和复制还需填写 destination"
	mailSendHelp      = "to 为非空邮箱地址数组，收件、抄送和密送合计最多 50 个，subject 为不超过 180 字的单行主题，body 为纯文本"
)

var messageRef = regexp.MustCompile(`^m_[A-Za-z0-9_-]{34,}$`)

func validMailID(id string) bool { return len(id) <= 1402 && messageRef.MatchString(id) }

var mailOperations = map[string]operation{
	"folders": service(serviceRule{}),
	"list":    service(serviceRule{optional: mailListFields, check: mailFilters}),
	"search":  service(serviceRule{optional: mailListFields + " query from to subject startDate endDate", check: mailSearch}),
	"read":    mailMessage("offset"),
	"download_attachment": service(serviceRule{required: "messageId index", check: func(f fields) bool {
		return validMailID(f.text("messageId")) && f.number("index", 1, 50, true)
	}, message: "请按 read 返回的 messageId 和附件序号 index（从 1 开始）下载"}),
	"send":         service(serviceRule{required: "to subject body", optional: "cc bcc attachments", message: mailSendHelp, after: mailContents(true, false)}),
	"reply":        service(serviceRule{required: "messageId body", optional: "attachments", after: mailContents(false, false)}),
	"reply_all":    service(serviceRule{required: "messageId body", optional: "attachments", after: mailContents(false, false)}),
	"forward":      service(serviceRule{required: "messageId to", optional: "cc bcc body attachments", after: mailContents(true, false)}),
	"create_draft": service(serviceRule{optional: mailDraftFields, after: mailContents(false, true)}),
	"update_draft": service(serviceRule{required: "messageId", optional: mailDraftFields, after: mailContents(false, true)}),
	"delete_draft": mailMessage(""),
	"send_draft":   mailMessage(""),
	"mark_read":    mailBatch(false),
	"mark_unread":  mailBatch(false),
	"star":         mailBatch(false),
	"unstar":       mailBatch(false),
	"move":         mailBatch(true),
	"copy":         mailBatch(true),
	"archive":      mailBatch(false),
	"trash":        mailBatch(false),
}

func mailFilters(f fields) bool {
	for _, k := range []string{"unread", "starred"} {
		if f[k] != nil && !f.bool(k) && string(f[k]) != "false" {
			return false
		}
	}
	return f["folder"] == nil || f.line("folder", 255)
}

func mailSearch(f fields) bool {
	if !mailFilters(f) {
		return false
	}
	filter := false
	for _, k := range []string{"query", "from", "to", "subject"} {
		if f[k] != nil {
			if !f.line(k, 254) {
				return false
			}
			filter = true
		}
	}
	for _, k := range []string{"startDate", "endDate"} {
		if f[k] != nil {
			if _, err := time.Parse(time.DateOnly, f.text(k)); err != nil {
				return false
			}
			filter = true
		}
	}
	return filter && (f["endDate"] == nil || f.text("startDate") <= f.text("endDate"))
}

func mailBatch(destination bool) operation {
	required := "messageIds"
	if destination {
		required += " destination"
	}
	return service(serviceRule{required: required, message: mailBatchHelp, check: func(f fields) bool {
		var ids []string
		if json.Unmarshal(f["messageIds"], &ids) != nil || len(ids) == 0 || len(ids) > 20 || destination && !f.line("destination", 255) {
			return false
		}
		seen := map[string]bool{}
		for _, id := range ids {
			if !validMailID(id) || seen[id] {
				return false
			}
			seen[id] = true
		}
		return true
	}})
}

func mailMessage(optional string) operation {
	return service(serviceRule{required: "messageId", optional: optional, check: func(f fields) bool { return validMailID(f.text("messageId")) }, message: mailIDHelp})
}

func mailContents(requireTo, draft bool) func(fields) error {
	return func(f fields) error {
		if f["messageId"] != nil && !validMailID(f.text("messageId")) {
			return invalid(mailIDHelp)
		}
		if draft && (len(f) == 0 || len(f) == 1 && f["messageId"] != nil) {
			return invalid("请至少提供一个要保存的草稿字段")
		}
		count := 0
		for _, key := range []string{"to", "cc", "bcc"} {
			if f[key] == nil {
				continue
			}
			var list []string
			if json.Unmarshal(f[key], &list) != nil {
				return invalid("to、cc、bcc 请分别填邮箱地址数组")
			}
			if requireTo && key == "to" && len(list) == 0 {
				return invalid("请在 to 中填写收件人地址")
			}
			count += len(list)
			if count > MaxMailRecipients {
				return invalid("请填写收件人，收件、抄送和密送合计最多 50 个地址")
			}
			for _, addr := range list {
				if !MailAddress(addr).Valid() {
					return invalid("收件人仅填完整邮箱地址，不含姓名或换行")
				}
			}
		}
		if f["subject"] != nil && !(draft && string(f["subject"]) == `""`) && !f.line("subject", 180) {
			return invalid(mailSendHelp)
		}
		if f["body"] != nil && !(draft && string(f["body"]) == `""`) {
			body := f.text("body")
			if strings.TrimSpace(body) == "" || len(body) > 16<<10 || strings.IndexFunc(body, func(r rune) bool {
				return r != '\n' && r != '\t' && (unicode.IsControl(r) || unicode.Is(unicode.Cf, r))
			}) >= 0 {
				return invalid("邮件正文须为 1–16384 字节的纯文本，换行用 \\n")
			}
		}
		if f["attachments"] != nil {
			var files []string
			if json.Unmarshal(f["attachments"], &files) != nil || len(files) > 50 {
				return invalid("attachments 请填最多 50 个助理主目录内的文件路径")
			}
			for _, file := range files {
				if !validLine(file, 4096) {
					return invalid("请使用文件工具返回的完整文件路径")
				}
			}
		}
		return nil
	}
}
