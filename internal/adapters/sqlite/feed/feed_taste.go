package feed

import (
	"context"
	"database/sql"
	"errors"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	feeddata "github.com/dearsprout/sprout/internal/features/feed/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func (s *FeedStore) FeedTaste(ctx context.Context, work workdata.Work, revision int64) (feeddata.TasteSnapshot, error) {
	var snapshot feeddata.TasteSnapshot
	tx, err := s.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return snapshot, err
	}
	defer func() { _ = tx.Rollback() }()
	input, err := readFeedTasteInput(ctx, tx, work, revision)
	if err != nil {
		return snapshot, err
	}
	snapshot.Input = input
	if len(input.Observations) == 0 {
		return snapshot, tx.Commit()
	}
	// Read streaks change independently of the model projection. Load only
	// the public labels and interaction state, even on a projection cache hit.
	rows, err := tx.QueryContext(ctx, feedObservations+` SELECT p.post_id,p.title,COALESCE(p.category,''),`+transaction.FeedPostTopic+`,
		p.published_at,s.seen_at,p.reaction IS NOT NULL OR p.active OR p.shared
		FROM observed p LEFT JOIN feed_post_reads s USING(post_id)
		WHERE p.published_at >= (strftime('%Y-%m-%d %H:%M:%f',utc_now(),'-180 days') || '000000+00:00')
		ORDER BY p.published_at DESC,p.post_id DESC`)
	if err != nil {
		return snapshot, err
	}
	snapshot.Posts, err = common.CollectRows(rows, func(row common.Scanner) (feeddata.TastePost, error) {
		var post feeddata.TastePost
		c := &post.Coverage
		err := row.Scan(&post.PostID, &c.Title, &c.Category, &c.Topic, common.TimeInto(&c.PublishedAt),
			common.NullableTimeInto(&post.SeenAt), &post.Engaged)
		return post, err
	})
	if err != nil {
		return snapshot, err
	}
	digest := input.Digest()
	err = tx.QueryRowContext(ctx, `SELECT notes_json FROM feed_taste_projections
		WHERE session_id=?1 AND prompt_revision=?2 AND projection_version=?3 AND input_sha256=?4`,
		work.SessionID, revision, feeddata.TasteProjectionVersion, common.SHA256Bind(digest[:])).Scan(common.JsonInto(&snapshot.Result))
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return snapshot, err
	}
	snapshot.Cached = err == nil
	if !snapshot.Cached {
		// Reuse only still-supported notes from the same brief on refresh failure.
		var previous []feeddata.TasteNote
		e := tx.QueryRowContext(ctx, `SELECT notes_json FROM feed_taste_projections WHERE session_id=?1 AND prompt_revision=?2 AND projection_version=?3`, work.SessionID, revision, feeddata.TasteProjectionVersion).Scan(common.JsonInto(&previous))
		if e != nil && !errors.Is(e, sql.ErrNoRows) {
			return snapshot, e
		}
		snapshot.Result = input.ValidatedNotes(previous)
	}
	return snapshot, tx.Commit()
}

func (s *FeedStore) SaveFeedTaste(ctx context.Context, work workdata.Work, input feeddata.TasteInput, notes []feeddata.TasteNote) (bool, error) {
	var stored bool
	err := s.Write(ctx, func(tx *common.Tx) error {
		current, err := readFeedTasteInput(ctx, tx, work, input.Revision)
		if err != nil {
			return err
		}
		digest := current.Digest()
		if len(current.Observations) == 0 || input.Digest() != digest {
			return nil
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO feed_taste_projections (session_id,prompt_revision,projection_version,input_sha256,notes_json)
			VALUES (?1,?2,?3,?4,?5) ON CONFLICT(session_id) DO UPDATE SET prompt_revision=excluded.prompt_revision,
			projection_version=excluded.projection_version,input_sha256=excluded.input_sha256,notes_json=excluded.notes_json,updated_at=utc_now()`,
			work.SessionID, input.Revision, feeddata.TasteProjectionVersion, common.SHA256Bind(digest[:]), common.JsonBind(current.ValidatedNotes(notes)))
		stored = err == nil
		return err
	})
	return stored, err
}

func readFeedTasteInput(ctx context.Context, tx *common.Tx, work workdata.Work, revision int64) (feeddata.TasteInput, error) {
	input := feeddata.TasteInput{Revision: revision}
	if !work.KindPolicy().FeedProduction {
		return input, recorderr.ErrInvalid
	}
	if _, err := transaction.AssertLease(ctx, tx, work); err != nil {
		return input, err
	}
	err := tx.QueryRowContext(ctx, `SELECT pref.prompt FROM feed_preferences pref
		JOIN active_session_settings s ON s.session_id=?1 AND s.is_primary
		JOIN active_sessions a ON a.session_id=s.session_id AND a.archived_at IS NULL
		WHERE pref.singleton AND pref.revision=?2`, work.SessionID, revision).Scan(&input.Brief)
	if errors.Is(err, sql.ErrNoRows) {
		return input, nil
	}
	if err != nil {
		return input, err
	}
	rows, err := tx.QueryContext(ctx, `WITH chat AS (
		SELECT 'chat:'||m.message_id AS id,m.role AS kind,'' AS post_id,'' AS title,'' AS category,
			substr(m.body,1,640) AS words,'' AS verdict,m.created_at AS observed_at
		FROM active_messages m JOIN chat_events r USING(event_seq)
		JOIN active_session_events s USING(event_seq)
		WHERE s.session_id=?1 AND m.role IN ('user','assistant') AND r.visibility='visible'
			AND m.created_at>=(strftime('%Y-%m-%d %H:%M:%f', 'now', '-14 days') || '000000+00:00') AND trim(COALESCE(m.body,''))<>''
			AND NOT EXISTS (SELECT 1 FROM feed_events e WHERE e.kind='discussion_recorded' AND e.discussion_message_id=m.message_id)
		ORDER BY m.event_seq DESC LIMIT 24
	), discussion AS (
		SELECT 'discuss:'||e.revision,'discussion',p.post_id,p.title,COALESCE(p.category,''),
			substr(m.body,1,640),'',e.created_at
		FROM feed_events e JOIN active_feed_posts p USING(post_id)
		JOIN active_messages m ON m.message_id=e.discussion_message_id
		JOIN chat_events r USING(event_seq) JOIN active_session_events s USING(event_seq)
		WHERE e.kind='discussion_recorded' AND s.session_id=e.discussion_session_id
			AND m.role='user' AND r.visibility='visible' AND trim(COALESCE(m.body,''))<>''
			AND e.created_at>=(strftime('%Y-%m-%d %H:%M:%f', 'now', '-180 days') || '000000+00:00')
		ORDER BY e.revision DESC LIMIT 32
	), reactions AS (
		SELECT 'reaction:'||p.post_id,'reaction',p.post_id,p.title,COALESCE(p.category,''),'',p.reaction,p.reaction_at
		FROM active_feed_posts p WHERE p.origin='generated' AND p.reaction IS NOT NULL
			AND p.reaction_at>=(strftime('%Y-%m-%d %H:%M:%f', 'now', '-180 days') || '000000+00:00')
		ORDER BY p.reaction_at DESC,p.post_id LIMIT 48
	), shares AS (
		SELECT 'share:'||e.revision,'share',p.post_id,p.title,COALESCE(p.category,''),'','shared',e.created_at
		FROM feed_events e JOIN active_feed_posts p USING(post_id)
		WHERE e.kind='share_recorded' AND e.created_at>=(strftime('%Y-%m-%d %H:%M:%f', 'now', '-180 days') || '000000+00:00')
		ORDER BY e.revision DESC LIMIT 24
	)
	SELECT * FROM chat UNION ALL SELECT * FROM discussion UNION ALL SELECT * FROM reactions UNION ALL SELECT * FROM shares
	ORDER BY observed_at,id`, work.SessionID)
	if err != nil {
		return input, err
	}
	input.Observations, err = common.CollectRows(rows, func(row common.Scanner) (feeddata.TasteObservation, error) {
		var observed feeddata.TasteObservation
		err := row.Scan(&observed.ID, &observed.Kind, &observed.PostID, &observed.Title, &observed.Category,
			&observed.Text, &observed.Verdict, common.TimeInto(&observed.At))
		observed.At = observed.At.UTC()
		return observed, err
	})
	if err == nil {
		input.Observations = compactTasteContext(input.Observations)
	}
	return input, err
}

func compactTasteContext(observations []feeddata.TasteObservation) []feeddata.TasteObservation {
	var out []feeddata.TasteObservation
	for i, o := range observations {
		if o.Kind == "assistant" {
			if i+1 >= len(observations) || observations[i+1].Kind != "user" {
				continue
			}
			chars := []rune(o.Text)
			if len(chars) > 160 {
				o.Text = string(chars[:160]) + "…"
			}
		}
		out = append(out, o)
	}
	return out
}
