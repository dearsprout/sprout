package mail

import (
	"encoding/json"
	"errors"

	"github.com/dearsprout/sprout/internal/adapters/connector/internal/auth"
	cc "github.com/dearsprout/sprout/internal/capabilities/connector"
	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
)

var unsafeMove = mailInvalid("邮箱缺少 MOVE 和 UIDPLUS，无法只移动选中的邮件，请在邮箱中操作")
var ErrNotDraft = mailInvalid("这封邮件没有草稿标记，或不在草稿箱，请重新查询草稿")

func verifyTargets(c *imapclient.Client, set imap.UIDSet, draft bool) error {
	rows, err := c.Fetch(set, &imap.FetchOptions{UID: true, Flags: true}).Collect()
	if err != nil {
		return cc.ErrProviderUnreachable
	}
	var found imap.UIDSet
	for _, row := range rows {
		if row.UID == 0 || !set.Contains(row.UID) || hasFlag(row.Flags, imap.FlagDeleted) {
			return ErrStale
		}
		if draft && !hasFlag(row.Flags, imap.FlagDraft) {
			return ErrNotDraft
		}
		found.AddNum(row.UID)
	}
	if found.String() != set.String() {
		return ErrStale
	}
	return nil
}

func organize(c *imapclient.Client, v auth.Credential, cmd string, a mailTarget) (json.RawMessage, error) {
	draft := cmd == "delete_draft"
	if draft {
		a.MessageIDs = []string{a.MessageID}
	}
	if len(a.MessageIDs) == 0 {
		return nil, cc.ErrInvalidInvocation
	}
	ref, err := resolveMail(c, v, a.MessageIDs[0], cmd != "copy")
	if err != nil {
		return nil, err
	}
	var set imap.UIDSet
	for _, id := range a.MessageIDs {
		r, e := parseMailID(v, id)
		if e != nil || r.folder != ref.folder || r.validity != ref.validity || set.Contains(r.uid) {
			return nil, ErrStale
		}
		set.AddNum(r.uid)
	}
	if err = verifyTargets(c, set, draft); err != nil {
		return nil, err
	}
	out := map[string]any{"count": len(a.MessageIDs)}
	switch cmd {
	case "mark_read", "mark_unread", "star", "unstar":
		flag, op := imap.FlagSeen, imap.StoreFlagsAdd
		if cmd == "star" || cmd == "unstar" {
			flag = imap.FlagFlagged
		}
		if cmd == "mark_unread" || cmd == "unstar" {
			op = imap.StoreFlagsDel
		}
		err = storeMailFlag(c, set, flag, op)
	case "move", "copy", "archive", "trash", "delete_draft":
		folders, e := listMailFolders(c, v, false)
		if e != nil {
			return nil, e
		}
		if draft {
			if e = checkDraftFolder(folders, ref); e != nil {
				return nil, e
			}
		}
		dest, e := folders.destination(cmd, a.Destination, v.Variant)
		if e != nil {
			return nil, e
		}
		if dest == ref.folder {
			return nil, mailInvalid("目标与原文件夹相同，请重新选择")
		}
		out["destination"] = dest
		if _, e = safeMail(out, v.Secret); e != nil {
			return nil, e
		}
		err = transfer(c, set, dest, cmd == "copy")
	default:
		return nil, cc.ErrInvalidInvocation
	}
	if err != nil {
		return nil, err
	}
	return json.Marshal(out)
}

func (fs mailFolders) destination(cmd, name, variant string) (string, error) {
	switch cmd {
	case "archive":
		for _, f := range fs {
			if f.Role == "archive" {
				return fs.unique("archive")
			}
		}
		if variant == "gmail" {
			return fs.unique("all")
		}
		return fs.unique("archive")
	case "trash", "delete_draft":
		return fs.unique("trash")
	}
	for _, f := range fs {
		if f.Name != name {
			continue
		}
		if cmd == "move" && (f.Role == "trash" || knownRole(variant, name) == "trash") {
			return "", mailInvalid("移到已删除请使用 trash")
		}
		return name, nil
	}
	return "", mailInvalid("未找到目标文件夹，请用 folders 查询并原样填写 destination")
}

func checkDraftFolder(fs mailFolders, r mailRef) error {
	name, e := fs.unique("drafts")
	if e != nil {
		return e
	}
	if name != r.folder {
		return ErrNotDraft
	}
	return nil
}

func storeMailFlag(c *imapclient.Client, set imap.UIDSet, flag imap.Flag, op imap.StoreFlagsOp) error {
	if c.Store(set, &imap.StoreFlags{Op: op, Silent: true, Flags: []imap.Flag{flag}}, nil).Close() != nil {
		return cc.ErrInvocationUnknown
	}
	return nil
}

func canMove(c *imapclient.Client) bool {
	return c.Caps().Has(imap.CapMove) || c.Caps().Has(imap.CapUIDPlus)
}

func transfer(c *imapclient.Client, set imap.UIDSet, dest string, copyOnly bool) error {
	// go-imap's implicit MOVE fallback may issue a global EXPUNGE and
	// pipelines STORE even on COPY failure. Sequence each step explicitly.
	if !copyOnly && c.Caps().Has(imap.CapMove) {
		if _, err := c.Move(set, dest).Wait(); err != nil {
			return cc.ErrInvocationUnknown
		}
		return nil
	}
	if !copyOnly && !c.Caps().Has(imap.CapUIDPlus) {
		return unsafeMove
	}
	result, err := c.Copy(set, dest).Wait()
	if err != nil {
		var status *imap.Error
		if errors.As(err, &status) {
			return mailInvalid("邮箱拒绝复制，原邮件未删除，请核对目标和可用空间")
		}
		return cc.ErrInvocationUnknown
	}
	if len(result.SourceUIDs) > 0 && result.SourceUIDs.String() != set.String() {
		return cc.ErrInvocationUnknown
	}
	if copyOnly {
		return nil
	}
	if e := storeMailFlag(c, set, imap.FlagDeleted, imap.StoreFlagsAdd); e != nil {
		return e
	}
	if c.UIDExpunge(set).Close() != nil {
		return cc.ErrInvocationUnknown
	}
	return nil
}
