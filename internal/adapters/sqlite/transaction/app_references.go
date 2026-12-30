package transaction

import (
	"context"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
)

func AppReferencesForWork(ctx context.Context, tx *common.Tx, work workdata.Work) ([]chatdata.Card, error) {
	rows, err := tx.QueryContext(ctx, `SELECT DISTINCT b.payload_json->>'published',p.title,''
        FROM work_records b JOIN active_work_items child USING(work_id)
        JOIN active_work_items delivery ON delivery.work_id=?1 AND delivery.session_id=?2
        JOIN active_session_settings p ON p.session_id=b.payload_json->>'published' AND p.kind='app'
        JOIN active_sessions a ON a.session_id=p.session_id AND a.archived_at IS NULL
        WHERE b.domain='app_builder' AND delivery.metadata_json->>'delegationContinuation'=1
        AND child.session_id=?2 AND child.metadata_json->>'delegationRecipientId'=delivery.parent_work_id
        AND child.created_at<=delivery.created_at AND child.status='completed'
        ORDER BY a.created_at DESC,p.session_id LIMIT 4`, work.ID, work.SessionID)
	if err != nil {
		return nil, err
	}
	return common.CollectRows(rows, func(row common.Scanner) (chatdata.Card, error) {
		ref := chatdata.Card{Kind: "app"}
		err := row.Scan(&ref.ID, &ref.Title, &ref.Summary)
		return ref, err
	})
}
