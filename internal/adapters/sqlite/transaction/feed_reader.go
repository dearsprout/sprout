package transaction

import (
	"context"
	"database/sql"
	"errors"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	feeddata "github.com/dearsprout/sprout/internal/features/feed/contract"
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"
)

// Match by title within the run as discarded drafts can shift positions.
const FeedPostTopic = `COALESCE((SELECT story.value->>'$.assignment.topic'
			FROM work_records w, json_each(w.payload_json,'$.feed.stories') story
			WHERE w.work_id=COALESCE(p.feed_work_id,p.edition_work_id) AND w.domain='feed'
			AND story.value->>'$.draft.title'=p.title),'')`

type publicationReader struct{ tx *common.Tx }

func (r publicationReader) Revision(ctx context.Context) (int64, error) {
	var revision int64
	err := r.tx.QueryRowContext(ctx, `SELECT revision FROM feed_preferences WHERE singleton`).Scan(&revision)
	return revision, err
}

func (r publicationReader) Session(ctx context.Context, workID string) (string, bool, error) {
	var sessionID string
	var primary bool
	err := r.tx.QueryRowContext(ctx, `SELECT w.session_id,EXISTS (
				SELECT 1 FROM active_session_settings s JOIN active_sessions a USING(session_id)
				WHERE s.session_id=w.session_id AND s.is_primary AND a.archived_at IS NULL
			) FROM active_work_items w WHERE w.work_id=?1`, workID).Scan(&sessionID, &primary)
	return sessionID, primary, err
}

func (r publicationReader) Goal(ctx context.Context, sessionID, id string) (feeddata.ReaderContextItem, bool, error) {
	item, err := ReadFeedReaderGoal(r.tx.QueryRowContext(ctx, FeedReaderGoalsQuery+` AND goal_id=?2`, sessionID, id, FeedReaderTextBytes), sessionID)
	if errors.Is(err, sql.ErrNoRows) {
		return item, false, nil
	}
	return item, true, err
}

func (r publicationReader) Memory() *proactivitydata.UserContext {
	return common.TransactionContext(r.tx)
}
