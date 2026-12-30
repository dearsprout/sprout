package mail

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"strings"

	"github.com/dearsprout/sprout/internal/adapters/connector/internal/auth"
	cc "github.com/dearsprout/sprout/internal/capabilities/connector"
	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
)

type mailRef struct {
	folder   string
	validity uint32
	uid      imap.UID
}

func mailTag(v auth.Credential, b []byte) []byte {
	mac := hmac.New(sha256.New, []byte(v.Revision))
	mac.Write([]byte(v.Variant + "\x00" + v.Address + "\x00"))
	mac.Write(b)
	return mac.Sum(nil)[:16]
}

func MessageID(v auth.Credential, folder string, validity uint32, uid imap.UID) string {
	b := binary.BigEndian.AppendUint32(nil, validity)
	b = binary.BigEndian.AppendUint32(b, uint32(uid))
	b = append(b, folder...)
	return "m_" + base64.RawURLEncoding.EncodeToString(append(b, mailTag(v, b)...))
}

func parseMailID(v auth.Credential, id string) (mailRef, error) {
	token, ok := strings.CutPrefix(id, "m_")
	b, err := base64.RawURLEncoding.Strict().DecodeString(token)
	n := len(b) - 16
	if !ok || err != nil || n < 9 || !hmac.Equal(mailTag(v, b[:n]), b[n:]) {
		return mailRef{}, ErrStale
	}
	r := mailRef{string(b[8:n]), binary.BigEndian.Uint32(b), imap.UID(binary.BigEndian.Uint32(b[4:]))}
	if r.uid == 0 || r.validity == 0 {
		return mailRef{}, ErrStale
	}
	return r, nil
}

func selectMail(c *imapclient.Client, folder string, write bool) (uint32, error) {
	box, err := c.Select(folder, &imap.SelectOptions{ReadOnly: !write}).Wait()
	if err != nil {
		var status *imap.Error
		if errors.As(err, &status) {
			return 0, ErrStale
		}
		return 0, cc.ErrProviderUnreachable
	}
	if box.UIDValidity == 0 {
		return 0, ErrStale
	}
	if write && box.ReadOnly {
		return 0, mailInvalid("这个文件夹只能读取，请在邮箱中操作")
	}
	return box.UIDValidity, nil
}

func resolveMail(c *imapclient.Client, v auth.Credential, id string, write bool) (mailRef, error) {
	r, err := parseMailID(v, id)
	if err != nil {
		return r, err
	}
	value, err := selectMail(c, r.folder, write)
	if err != nil {
		return r, err
	}
	if value != r.validity {
		return r, ErrStale
	}
	return r, nil
}

type mailFolder struct {
	Name   string  `json:"name"`
	Role   string  `json:"role"`
	Total  *uint32 `json:"total,omitempty"`
	Unread *uint32 `json:"unread,omitempty"`
}
type mailFolders []mailFolder

var mailRoles = map[string]string{"inbox": "收件箱", "sent": "已发送", "drafts": "草稿", "trash": "已删除", "archive": "归档", "all": "全部", "junk": "垃圾", "flagged": "星标"}

// Only complete system names are recognized. A user folder containing a
// system name, including a nested folder, is not a substitute.
func knownRole(variant, name string) string {
	if strings.EqualFold(name, "INBOX") {
		return "inbox"
	}
	switch variant {
	case "gmail":
		prefix, leaf, ok := strings.Cut(name, "/")
		if !ok || prefix != "[Gmail]" && prefix != "[Google Mail]" {
			return ""
		}
		return map[string]string{
			"Sent Mail": "sent", "已发邮件": "sent", "已发送邮件": "sent", "Drafts": "drafts", "草稿": "drafts", "草稿箱": "drafts",
			"Trash": "trash", "Bin": "trash", "已删除邮件": "trash", "垃圾箱": "trash", "All Mail": "all", "所有邮件": "all",
			"Spam": "junk", "垃圾邮件": "junk", "Starred": "flagged", "已加星标": "flagged", "星标邮件": "flagged",
		}[leaf]
	case "icloud":
		return map[string]string{"Sent Messages": "sent", "Sent": "sent", "Drafts": "drafts", "Deleted Messages": "trash", "Trash": "trash", "Archive": "archive", "Junk": "junk"}[name]
	case "qq", "163", "126":
		return map[string]string{
			"Sent Messages": "sent", "Sent": "sent", "已发送": "sent", "已发送邮件": "sent", "已发邮件": "sent",
			"Drafts": "drafts", "草稿箱": "drafts", "Deleted Messages": "trash", "Trash": "trash", "已删除": "trash", "已删除邮件": "trash",
			"Junk": "junk", "Spam": "junk", "垃圾邮件": "junk", "垃圾箱": "junk", "Archive": "archive", "归档": "archive",
			"星标邮件": "flagged", "红旗邮件": "flagged", "全部邮件": "all",
		}[name]
	}
	return ""
}

func listMailFolders(c *imapclient.Client, v auth.Credential, counts bool) (mailFolders, error) {
	opts := &imap.ListOptions{ReturnSpecialUse: c.Caps().Has(imap.CapSpecialUse)}
	status := &imap.StatusOptions{NumMessages: true, NumUnseen: true}
	if counts && c.Caps().Has(imap.CapListStatus) {
		opts.ReturnStatus = status
	}
	rows, err := c.List("", "*", opts).Collect()
	if err != nil && (opts.ReturnSpecialUse || opts.ReturnStatus != nil) {
		rows, err = c.List("", "*", nil).Collect()
	}
	if err != nil {
		return nil, cc.ErrProviderUnreachable
	}
	var folders mailFolders
	marked := map[string]bool{}
	for _, row := range rows {
		f := mailFolder{Name: row.Mailbox}
		skip := false
		for _, a := range row.Attrs {
			key := strings.ToLower(strings.TrimPrefix(string(a), "\\"))
			if key == "noselect" || key == "nonexistent" {
				skip = true
			}
			if mailRoles[key] != "" && f.Role != "trash" {
				f.Role = key
			}
		}
		if skip || f.Name == "" {
			continue
		}
		if strings.EqualFold(f.Name, "INBOX") {
			f.Role = "inbox"
		}
		if f.Role != "" {
			marked[f.Role] = true
		}
		if counts {
			s := row.Status
			if s == nil || s.NumMessages == nil || s.NumUnseen == nil {
				s, _ = c.Status(f.Name, status).Wait()
			}
			if s != nil {
				f.Total, f.Unread = s.NumMessages, s.NumUnseen
			}
		}
		folders = append(folders, f)
	}
	for i, f := range folders {
		if role := knownRole(v.Variant, f.Name); f.Role == "" && !marked[role] {
			folders[i].Role = role
		}
	}
	return folders, nil
}

func (fs mailFolders) unique(role string) (string, error) {
	var name string
	for _, f := range fs {
		if f.Role != role {
			continue
		}
		if name != "" {
			return "", mailInvalid("有多个「" + mailRoles[role] + "」文件夹，请在邮箱中确认后操作")
		}
		name = f.Name
	}
	if name == "" {
		return "", mailInvalid("无法确认「" + mailRoles[role] + "」文件夹，请用 folders 查看或在邮箱中操作")
	}
	return name, nil
}

func foldersResult(c *imapclient.Client, v auth.Credential) (json.RawMessage, error) {
	fs, err := listMailFolders(c, v, true)
	if err != nil {
		return nil, err
	}
	missing := []string{}
	for _, role := range []string{"inbox", "sent", "drafts", "trash", "archive", "all", "junk", "flagged"} {
		if _, e := fs.unique(role); e != nil {
			missing = append(missing, mailRoles[role])
		}
	}
	rows := make([]any, 0, len(fs))
	out := map[string]any{"unresolved": missing}
	for _, f := range fs {
		if _, err := safeMail(f, v.Secret); err != nil {
			rows = append(rows, map[string]bool{"withheld": true})
			continue
		}
		rows = append(rows, f)
		if f.Total == nil || f.Unread == nil {
			out["warning"] = "部分文件夹没有返回邮件数量，缺失项不代表零"
		}
	}
	out["folders"] = rows
	return safeMail(out, v.Secret)
}
