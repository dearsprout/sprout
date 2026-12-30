package transaction

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"unicode"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	browser "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
)

func messageOrigin(raw string) (origin, host string) {
	if len(raw) > 4096 || strings.ContainsAny(raw, "\\\r\n\t") {
		return "", ""
	}
	parsed, err := url.Parse(raw)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") ||
		parsed.Hostname() == "" || parsed.User != nil || strings.Contains(parsed.Host, "%") {
		return "", ""
	}
	display := url.URL{Scheme: parsed.Scheme, Host: strings.ToLower(parsed.Host)}
	return display.String(), display.Hostname()
}

func LinkReference(text string) (chatdata.Card, bool) {
	text = strings.TrimSpace(text)
	if strings.ContainsFunc(text, unicode.IsSpace) {
		return chatdata.Card{}, false
	}
	origin, host := messageOrigin(text)
	if origin == "" {
		return chatdata.Card{}, false
	}
	id := fmt.Sprintf("link-%x", sha256.Sum256([]byte(origin)))
	return chatdata.Card{Kind: "link", ID: id, Title: host, URL: origin}, true
}

// BrowserChat uses the same persisted owner for cards and foreground window retention.
func BrowserChat(ctx context.Context, tx *common.Tx, session, work string) (workdata.Work, bool, error) {
	const byID = WorkSelect + " WHERE w.session_id=?1 AND w.work_id=?2"
	var cursor json.RawMessage
	owner, err := ScanWork(tx.QueryRowContext(ctx, byID, session, work), &cursor)
	if err != nil {
		return owner, false, err
	}
	chat := owner
	if owner.DelegationRecipientID != "" {
		chat, err = ScanWork(tx.QueryRowContext(ctx, byID, session, owner.DelegationRecipientID), &cursor)
		if err != nil || !tx.Rules.Delegation.BrowserOwner(chat, owner) {
			return owner, false, err
		}
	}
	return owner, chat.InteractiveChat() && (chat.SessionKind == chatdata.SessionChat || chat.SessionKind == chatdata.SessionSideChat), nil
}

// Only the first ready transition and a fresh delegation of a live window
// reach this point. Returning control only updates the existing card.
func AnnounceBrowserWindow(ctx context.Context, tx *common.Tx, run browser.Run) error {
	if err := AppendBrowserUpdate(ctx, tx, run); err != nil || run.WorkID == "" {
		return err
	}
	owner, foreground, err := BrowserChat(ctx, tx, run.SessionID, run.WorkID)
	if err != nil || !foreground {
		return err
	}
	origin, host := messageOrigin(run.URL)
	title := cmp.Or(strings.TrimSpace(owner.DelegationTitle), run.Title)
	title = strings.Join(strings.FieldsFunc(title, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }), " ")
	if strings.Contains(title, "://") || title == "" {
		title = cmp.Or(host, "Browser task")
	}
	if runes := []rune(title); len(runes) > 120 {
		title = string(runes[:119]) + "…"
	}
	// Clients treat a work-bound assistant message as that turn's streamed answer.
	ref := chatdata.Card{Kind: "browser_run", ID: run.ID, Title: title, Summary: host, URL: origin}
	_, err = AppendCardMessage(ctx, tx, run.SessionID, "", chatdata.Message{Role: "assistant", Cards: []chatdata.Card{ref}})
	return err
}
