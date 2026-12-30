package transaction

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	feeddata "github.com/dearsprout/sprout/internal/features/feed/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

const FeedPostOrder = `COALESCE(p.sort_at,p.published_at),COALESCE(p.sort_post_id,p.post_id)`

const FeedPostSelect = `SELECT p.post_id,p.origin,p.icon,COALESCE(p.category,''),p.title,p.body,COALESCE(p.why,''),
	COALESCE(p.source_url,''),COALESCE(p.image_session_id,''),COALESCE(a.artifact_id,''),p.published_at,p.reaction,p.discussion_count,
	s.seen_at,p.revision,p.editorial_json,COALESCE(p.feed_work_id,p.edition_work_id,''),p.position,` + FeedPostOrder + `
	FROM active_feed_posts p LEFT JOIN active_artifacts a
	ON a.session_id=p.image_session_id AND a.artifact_id=p.image_artifact_id AND a.deleted_at IS NULL
	LEFT JOIN feed_post_reads s USING(post_id)`

func ReadFeedPost(row common.Scanner) (feeddata.Post, error) {
	return ReadFeedPagePost(row, &feeddata.Cursor{})
}

func ReadFeedPagePost(row common.Scanner, position *feeddata.Cursor) (feeddata.Post, error) {
	var post feeddata.Post
	var sessionID, artifactID string
	err := row.Scan(&post.ID, &post.Origin, &post.Icon, &post.Category, &post.Title, &post.Body, &post.Why,
		&post.SourceURL, &sessionID, &artifactID, common.TimeInto(&post.PublishedAt), &post.Reaction, &post.Discussions, common.NullableTimeInto(&post.SeenAt), &post.PostRevision, common.JsonInto(&post.Editorial), &post.EditionID, &post.Position, common.TimeInto(&position.PublishedAt), &position.ID)
	if artifactID != "" {
		post.ImageURL = "/api/v1/sessions/" + url.PathEscape(sessionID) + "/artifacts/" + url.PathEscape(artifactID) + "/content"
	} else if post.CoverID != "" {
		post.ImageURL = "/api/v1/feed/posts/" + url.PathEscape(post.ID) + "/image"
	}
	post.PublishedAt = post.PublishedAt.UTC()
	position.PublishedAt = position.PublishedAt.UTC()
	if post.SeenAt != nil {
		seen := post.SeenAt.UTC()
		post.SeenAt = &seen
	}
	return post, Missing(err)
}

func AppendFeedEvent(ctx context.Context, tx *common.Tx, kind, postID, runID string) (int64, error) {
	var revision int64
	err := tx.QueryRowContext(ctx, `INSERT INTO feed_events(kind,post_id,feed_work_id) VALUES(?1,NULLIF(?2,''),NULLIF(?3,''))
		RETURNING revision`, kind, postID, runID).Scan(&revision)
	return revision, err
}

const (
	FeedReaderGoalLimit = 12
	FeedReaderTextBytes = feeddata.ReaderTextBytes
)

const FeedReaderGoalsQuery = `SELECT goal_id,substr(COALESCE(NULLIF(title,'')||char(10),'')||COALESCE(NULLIF(summary,'')||char(10),'')||body,1,?3),
	COALESCE(updated_at,created_at,utc_now()),source,status FROM active_goals WHERE session_id=?1 AND status='active'`

func ReadFeedReaderGoal(row common.Scanner, sessionID string) (feeddata.ReaderContextItem, error) {
	item := feeddata.ReaderContextItem{Kind: "goal"}
	err := row.Scan(&item.ID, &item.Text, common.TimeInto(&item.At), &item.Source, &item.Status)
	item.ID, item.Text, item.At = "goal:"+sessionID+":"+item.ID, feedReaderExcerpt(item.Text), item.At.UTC()
	return item, err
}

func feedReaderExcerpt(value string) string {
	value = strings.TrimSpace(value)
	if len(value) <= FeedReaderTextBytes {
		return value
	}
	n := FeedReaderTextBytes
	for n > 0 && !utf8.RuneStart(value[n]) {
		n--
	}
	return value[:n]
}

func StartFeedRun(ctx context.Context, tx *common.Tx, id string) error {
	result, err := tx.ExecContext(ctx, `UPDATE feed_runs SET started_at=utc_now() WHERE work_id=?1 AND started_at IS NULL`, id)
	if err != nil || common.Affected(result) == 0 {
		return err
	}
	_, err = AppendFeedEvent(ctx, tx, "run_changed", "", id)
	return err
}

func FinishFeedRun(ctx context.Context, tx *common.Tx, id, status, result string) error {
	if _, err := tx.ExecContext(ctx, `UPDATE feed_runs SET
 stage_metrics_json=(SELECT payload_json->'$.feed.stageMetrics' FROM work_records WHERE work_id=?1 AND domain='feed'),
 terminal_reason=CASE WHEN ?2='cancelled' THEN 'cancelled' ELSE COALESCE(NULLIF((SELECT payload_json->>'$.feed.terminalReason' FROM work_records WHERE work_id=?1 AND domain='feed'),''),CASE WHEN ?2='failed' THEN 'model_error' ELSE '' END) END
 WHERE work_id=?1`, id, status); err != nil {
		return err
	}
	if status != "completed" {
		_, err := tx.ExecContext(ctx, `INSERT INTO feed_events(kind,feed_work_id)
			SELECT 'run_changed',work_id FROM feed_runs WHERE work_id=?1`, id)
		return err
	}
	var saved struct {
		Feed feeddata.FinalEditorialContext `json:"feed"`
		Plan json.RawMessage                `json:"plan"`
	}
	if err := tx.QueryRowContext(ctx, "SELECT payload_json FROM work_records WHERE work_id=? AND domain='feed'", id).Scan(common.JsonInto(&saved)); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return recorderr.ErrInvalid
		}
		return err
	}
	if saved.Feed.Version != feeddata.DeskVersion {
		return recorderr.ErrInvalid
	}
	var plan feeddata.Plan
	if json.Unmarshal(saved.Plan, &plan) != nil || !saved.Feed.Written {
		return recorderr.ErrInvalid
	}
	publication, err := tx.Rules.Feed.ParsePublication(result)
	if err != nil {
		return err
	}
	drafts, rejected, err := tx.Rules.Feed.CurrentDraftContext(ctx, publicationReader{tx}, id, plan, publication.Drafts, saved.Feed)
	if err != nil {
		return err
	}
	if len(rejected) > 0 {
		var warnings []string
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(payload_json->'$.feed.warnings','[]') FROM work_records WHERE work_id=?1 AND domain='feed'`, id).Scan(common.JsonInto(&warnings)); err != nil {
			return err
		}
		for _, reason := range rejected {
			if !slices.Contains(warnings, reason) {
				warnings = append(warnings, reason)
			}
		}
		if _, err := tx.ExecContext(ctx, `UPDATE work_records SET payload_json=json_set(payload_json,'$.feed.warnings',json(?2)) WHERE work_id=?1 AND domain='feed'`, id, common.JsonBind(warnings)); err != nil {
			return err
		}
		if len(drafts) == 0 {
			if _, err := tx.ExecContext(ctx, `UPDATE feed_runs SET terminal_reason='preferences_changed' WHERE work_id=?1`, id); err != nil {
				return err
			}
		}
	}
	return publishFeedPublication(ctx, tx, id, drafts)
}

func publishFeedPublication(ctx context.Context, tx *common.Tx, id string, drafts []feeddata.Draft) error {
	if len(drafts) == 0 {
		if _, err := tx.ExecContext(ctx, `UPDATE feed_runs SET is_closed_empty=true,terminal_reason=CASE WHEN terminal_reason='' THEN 'no_new_story' ELSE terminal_reason END WHERE work_id=?1`, id); err != nil {
			return err
		}
		_, err := AppendFeedEvent(ctx, tx, "run_changed", "", id)
		return err
	}
	publishedAt := time.Now().UTC()
	for position, draft := range drafts {
		if err := publishFeedDraft(ctx, tx, id, feedPostID(id, position, len(drafts)), position, draft, publishedAt); err != nil {
			return err
		}
	}
	return EnqueueFeedEdition(ctx, tx, id, len(drafts), publishedAt)
}

func feedPostID(runID string, position, count int) string {
	base := fmt.Sprintf("post-%x", sha256.Sum256([]byte(runID)))
	if count == 1 {
		return base
	}
	// Equal publication timestamps use descending IDs as their page tie-breaker.
	return fmt.Sprintf("%s-%d", base, feeddata.MaxDrafts-position)
}

func publishFeedDraft(ctx context.Context, tx *common.Tx, id, postID string, position int, draft feeddata.Draft, publishedAt time.Time) error {
	inserted, err := tx.ExecContext(ctx, `INSERT INTO feed_posts
		(post_id,feed_work_id,origin,category,title,body,why,source_url,image_session_id,image_artifact_id,position,edition_work_id,editorial_json,published_at,icon)
		SELECT ?2,CASE WHEN ?8=0 THEN f.work_id END,'generated',NULLIF(?3,''),?4,?5,?6,
			COALESCE(NULLIF(?7,''),f.source_url),CASE WHEN f.image_artifact_id IS NOT NULL THEN w.session_id END,
			f.image_artifact_id,?8,CASE WHEN ?8>0 THEN f.work_id END,?9,?10,?11
		FROM feed_runs f JOIN active_work_items w USING(work_id) WHERE f.work_id=?1`,
		id, postID, draft.Category, draft.Title, draft.Body, draft.Why, draft.SourceURL, position, common.JsonBind(draft.Editorial), common.TimeBind(publishedAt), string(draft.Icon))
	if err != nil {
		return err
	}
	if common.Affected(inserted) == 0 {
		return recorderr.ErrNotFound
	}
	_, err = AppendFeedEvent(ctx, tx, "post_published", postID, id)
	return err
}

func appendFeedDiscussion(ctx context.Context, tx *common.Tx, input workdata.Submission, message chatdata.Message) (string, error) {
	if err := MaterializeFeedWirePost(ctx, tx, input.FeedPostID); err != nil {
		return "", err
	}
	post, err := ReadFeedPost(tx.QueryRowContext(ctx, FeedPostSelect+` WHERE p.post_id=?1`, input.FeedPostID))
	if err != nil {
		return "", err
	}
	message.Cards = append([]chatdata.Card{feeddata.Reference(post)}, message.Cards...)
	id, err := AppendCardMessage(ctx, tx, input.SessionID, input.ID, message)
	if err != nil {
		return "", err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE feed_posts SET discussion_count=discussion_count+1 WHERE post_id=?1`, post.ID); err != nil {
		return "", err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO feed_events(kind,post_id,discussion_message_id,discussion_session_id)
		VALUES ('discussion_recorded',?1,?2,?3)`, post.ID, id, input.SessionID)
	return id, err
}
