package transaction

import (
	"context"
	"database/sql"
	"errors"
	"sort"
	"strings"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	chat "github.com/dearsprout/sprout/internal/features/chat/contract"
	data "github.com/dearsprout/sprout/internal/features/stickers/contract"
	widget "github.com/dearsprout/sprout/internal/features/widgets/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
)

func StickerReference(ctx context.Context, tx *common.Tx, id string) (chat.Card, error) {
	var s data.Sticker
	err := tx.QueryRowContext(ctx, "SELECT sticker_id,title,description,media_type,width,height FROM stickers WHERE sticker_id=? AND deleted_at IS NULL", id).Scan(&s.ID, &s.Title, &s.Description, &s.MediaType, &s.Width, &s.Height)
	if errors.Is(err, sql.ErrNoRows) {
		err = data.ErrNotFound
	}
	return s.Reference(), err
}

// Reserve explicit placements in reading order, leaving room for selection cards.
func InlineReferences(ctx context.Context, tx *common.Tx, w workdata.Work, text string, room int) (string, []chat.Card, error) {
	text, refs, err := WidgetReferences(ctx, tx, w, text)
	if err != nil {
		return "", nil, err
	}
	var ids []string
	data.Replace(text, func(id string) string { ids = append(ids, id); return "" })
	valid := map[string]chat.Card{}
	if len(ids) > 0 && w.InteractiveChat() {
		rows, err := tx.QueryContext(ctx, `SELECT DISTINCT s.sticker_id,s.title,s.description,s.media_type,s.width,s.height
 FROM json_each(?1) j JOIN stickers s ON s.sticker_id=j.value WHERE deleted_at IS NULL
 AND NOT EXISTS(SELECT 1 FROM run_events e JOIN active_messages m USING(event_seq)
 WHERE e.work_id=?2 AND m.role='assistant' AND e.payload_json->>'$.data.text'='[[sticker:'||s.sticker_id||']]')`, common.JsonArray(ids), w.ID)
		if err != nil {
			return "", nil, err
		}
		entries, err := common.CollectRows(rows, func(row common.Scanner) (chat.Card, error) {
			var s data.Sticker
			err := row.Scan(&s.ID, &s.Title, &s.Description, &s.MediaType, &s.Width, &s.Height)
			return s.Reference(), err
		})
		if err != nil {
			return "", nil, err
		}
		for _, ref := range entries {
			valid[ref.ID] = ref
		}
	}
	seen := map[string]bool{}
	text = data.Replace(text, func(id string) string {
		ref, ok := valid[id]
		if !ok || seen[id] {
			return ""
		}
		seen[id] = true
		if len(seen) > room {
			return data.Label(ref.Title)
		}
		refs = append(refs, ref)
		return data.Token(id)
	})
	pos := func(r chat.Card) int { return strings.Index(text, "[["+r.Kind+":"+r.ID+"]]") }
	sort.SliceStable(refs, func(i, j int) bool { return pos(refs[i]) < pos(refs[j]) })
	if len(refs) > room {
		text = widget.PlainText(text, refs[room:])
		for _, ref := range refs[room:] {
			if ref.Kind == "sticker" {
				text = strings.ReplaceAll(text, data.Token(ref.ID), data.Label(ref.Title))
			}
		}
		refs = refs[:room]
	}
	return text, refs, nil
}
