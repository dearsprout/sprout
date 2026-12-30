package transaction

import (
	"context"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	data "github.com/dearsprout/sprout/internal/features/widgets/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
)

const WidgetShown = `EXISTS(SELECT 1 FROM run_events e JOIN active_message_parts r USING(event_seq),json_each(r.cards_json) ref
			WHERE e.work_id=?1 AND e.kind='message.created' AND r.session_id=?2
			AND ref.value->>'kind'='widget' AND ref.value->>'id'=w.widget_id)`

// WidgetReferences resolves inline and standalone placements through the same
// session-bound lookup. Only a committed message counts as a presentation.
func WidgetReferences(ctx context.Context, tx *common.Tx, work workdata.Work, text string) (string, []chatdata.Card, error) {
	if !work.InteractiveChat() {
		return text, nil, nil
	}
	ids := data.IDs(text)
	if len(ids) == 0 {
		return text, nil, nil
	}
	rows, err := tx.QueryContext(ctx, `SELECT w.widget_id,w.display_text,w.fallback_text,
		`+WidgetShown+`
		FROM json_each(?3) i JOIN active_widgets w ON w.widget_id=i.value AND w.session_id=?2 ORDER BY i.key`,
		work.ID, work.SessionID, common.JsonArray(ids))
	if err != nil {
		return "", nil, err
	}
	candidates, err := common.CollectRows(rows, func(row common.Scanner) (data.Candidate, error) {
		var c data.Candidate
		c.SessionID = work.SessionID
		err := row.Scan(&c.ID, &c.DisplayText, &c.FallbackText, &c.Shown)
		return c, err
	})
	if err != nil {
		return "", nil, err
	}
	text, refs := data.Place(text, candidates)
	return text, refs, nil
}
