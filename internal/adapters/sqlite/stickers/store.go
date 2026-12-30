package stickers

import (
	"context"
	"database/sql"
	"errors"
	"sync"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	chat "github.com/dearsprout/sprout/internal/features/chat/contract"
	data "github.com/dearsprout/sprout/internal/features/stickers/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/shared/record"
)

type StickerStore struct {
	*common.DB
	mu      sync.Mutex
	changed chan struct{}
}

const columns = "sticker_id,title,description,is_favorite,created_by,media_type,width,height,is_animated,is_describing,created_at,content_sha256,attempt_count"

func scan(row common.Scanner) (data.Record, error) {
	var s data.Record
	err := row.Scan(&s.ID, &s.Title, &s.Description, &s.Favorite, &s.CreatedBy, &s.MediaType, &s.Width, &s.Height, &s.Animated, &s.Describing, common.TimeInto(&s.CreatedAt), &s.SHA256, &s.Attempts)
	if errors.Is(err, sql.ErrNoRows) {
		err = data.ErrNotFound
	}
	return s, err
}

func (s *StickerStore) Stickers(ctx context.Context) ([]data.Sticker, error) {
	rows, err := s.Pool.QueryContext(ctx, "SELECT "+columns+" FROM stickers WHERE deleted_at IS NULL ORDER BY created_at DESC,sticker_id")
	if err != nil {
		return nil, err
	}
	return common.CollectRows(rows, func(row common.Scanner) (data.Sticker, error) { r, e := scan(row); return r.Sticker, e })
}

// All hashes keep their files. Only live rows are eligible for repair.
func (s *StickerStore) StickerHashes(ctx context.Context) (map[string]bool, error) {
	rows, err := s.Pool.QueryContext(ctx, "SELECT content_sha256,deleted_at IS NULL FROM stickers")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	hashes := make(map[string]bool)
	for rows.Next() {
		var hash string
		var active bool
		if err := rows.Scan(&hash, &active); err != nil {
			return nil, err
		}
		hashes[hash] = active
	}
	return hashes, rows.Err()
}

func (s *StickerStore) InsertStickerIfAbsent(ctx context.Context, v data.Record) error {
	return s.Write(ctx, func(tx *common.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO stickers(sticker_id,title,description,is_favorite,created_by,media_type,width,height,is_animated,is_describing,content_sha256,created_at)
 VALUES(?,?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(content_sha256) DO NOTHING`, v.ID, v.Title, v.Description, v.Favorite, v.CreatedBy, v.MediaType, v.Width, v.Height, v.Animated, v.Describing, v.SHA256, common.TimeBind(v.CreatedAt))
		return err
	})
}

// Historical messages may still display a removed sticker. Explicit tool
// sources only address the active library.
func (s *StickerStore) ActiveSticker(ctx context.Context, id string) (data.Record, error) {
	return scan(s.Pool.QueryRowContext(ctx, "SELECT "+columns+" FROM stickers WHERE sticker_id=? AND deleted_at IS NULL", id))
}

func (s *StickerStore) StickerContent(ctx context.Context, id string) (data.Record, error) {
	return scan(s.Pool.QueryRowContext(ctx, `SELECT `+columns+` FROM stickers WHERE sticker_id=?1 AND (deleted_at IS NULL OR EXISTS(
 SELECT 1 FROM active_message_parts r,json_each(r.cards_json) j
 WHERE j.value->>'kind'='sticker' AND j.value->>'id'=?1))`, id))
}

func (s *StickerStore) StickerByHash(ctx context.Context, hash string) (data.Record, error) {
	return scan(s.Pool.QueryRowContext(ctx, "SELECT "+columns+" FROM stickers WHERE content_sha256=?", hash))
}

func (s *StickerStore) change(ctx context.Context, w *workdata.Work, fn func(*common.Tx) error) error {
	return s.Write(ctx, func(tx *common.Tx) error {
		if w != nil {
			if !w.InteractiveChat() {
				return record.ErrInvalid
			}
			if _, err := transaction.AssertLease(ctx, tx, *w); err != nil {
				return err
			}
		}
		return fn(tx)
	})
}

func (s *StickerStore) SaveSticker(ctx context.Context, v data.Record, src *data.StickerSource, w *workdata.Work) (data.Sticker, bool, error) {
	var out data.Record
	var pending bool
	err := s.change(ctx, w, func(tx *common.Tx) error {
		if src != nil {
			var ok bool
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM active_artifacts a JOIN active_sessions s USING(session_id)
 WHERE a.session_id=? AND a.artifact_id=? AND a.deleted_at IS NULL AND s.archived_at IS NULL AND a.media_type LIKE 'image/%')`, src.SessionID, src.ArtifactID).Scan(&ok); err != nil {
				return err
			}
			if !ok {
				return record.ErrNotFound
			}
		}
		if !v.Describing {
			if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM stickers WHERE content_sha256=? AND is_describing)", v.SHA256).Scan(&pending); err != nil {
				return err
			}
		}
		var err error
		out, err = scan(tx.QueryRowContext(ctx, `INSERT INTO stickers(sticker_id,title,description,is_favorite,created_by,media_type,width,height,is_animated,is_describing,content_sha256)
 VALUES(?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(content_sha256) DO UPDATE SET deleted_at=NULL,
 is_favorite=CASE WHEN excluded.created_by='user' THEN 1 ELSE is_favorite END,
 title=CASE WHEN is_describing AND NOT excluded.is_describing AND title='表情包' THEN excluded.title ELSE title END,
 description=CASE WHEN is_describing AND NOT excluded.is_describing AND description='' THEN excluded.description ELSE description END,
 is_describing=is_describing AND excluded.is_describing RETURNING `+columns, v.ID, v.Title, v.Description, v.Favorite, v.CreatedBy, v.MediaType, v.Width, v.Height, v.Animated, v.Describing, v.SHA256))
		if err == nil && pending && !out.Describing {
			return transaction.FinishStickerDescription(ctx, tx, out.Sticker)
		}
		return err
	})
	if err == nil && pending && !out.Describing {
		s.notify()
	}
	return out.Sticker, out.ID == v.ID, err
}

func (s *StickerStore) ChangeSticker(ctx context.Context, id string, p data.StickerChange, w *workdata.Work) (data.Sticker, error) {
	var v data.Record
	var pending bool
	if w != nil && p.Favorite != nil {
		return v.Sticker, record.ErrInvalid
	}
	err := s.change(ctx, w, func(tx *common.Tx) error {
		if p.Title != nil && p.Description != nil {
			if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM stickers WHERE sticker_id=? AND is_describing)", id).Scan(&pending); err != nil {
				return err
			}
		}
		var err error
		v, err = scan(tx.QueryRowContext(ctx, `UPDATE stickers SET is_favorite=coalesce(?2,is_favorite),title=coalesce(?3,title),
 description=coalesce(?4,description),is_describing=is_describing AND (?3 IS NULL OR ?4 IS NULL)
 WHERE sticker_id=?1 AND deleted_at IS NULL RETURNING `+columns, id, p.Favorite, p.Title, p.Description))
		if err == nil && pending && !v.Describing {
			return transaction.FinishStickerDescription(ctx, tx, v.Sticker)
		}
		return err
	})
	if err == nil && pending && !v.Describing {
		s.notify()
	}
	return v.Sticker, err
}

func (s *StickerStore) DeleteSticker(ctx context.Context, id string, w *workdata.Work) error {
	err := s.change(ctx, w, func(tx *common.Tx) error {
		_, err := scan(tx.QueryRowContext(ctx, "UPDATE stickers SET deleted_at=utc_now() WHERE sticker_id=? AND deleted_at IS NULL RETURNING "+columns, id))
		return err
	})
	if err == nil {
		s.notify()
	}
	return err
}

// Subscribe before reading the durable flag. A commit between the two either
// appears in the query or closes the channel for every interested chat.
func (s *StickerStore) PendingStickers(ctx context.Context, ids []string) (<-chan struct{}, error) {
	s.mu.Lock()
	if s.changed == nil {
		s.changed = make(chan struct{})
	}
	changed := s.changed
	s.mu.Unlock()
	var pending bool
	err := s.Pool.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM stickers
		WHERE sticker_id IN (SELECT value FROM json_each(?)) AND is_describing AND deleted_at IS NULL)`, common.JsonArray(ids)).Scan(&pending)
	if !pending || err != nil {
		return nil, err
	}
	return changed, nil
}

func (s *StickerStore) notify() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.changed != nil {
		close(s.changed)
		s.changed = nil
	}
}

func (s *StickerStore) NextSticker(ctx context.Context) (data.Record, error) {
	return scan(s.Pool.QueryRowContext(ctx, `SELECT `+columns+` FROM stickers WHERE is_describing=1 AND deleted_at IS NULL AND (next_attempt_at IS NULL OR next_attempt_at<=utc_now()) ORDER BY created_at LIMIT 1`))
}

// Manual edits win, including edits made while the model was running.
func (s *StickerStore) DescribeSticker(ctx context.Context, initial data.Record, title, description string, retry time.Time) error {
	err := s.Write(ctx, func(tx *common.Tx) error {
		v, err := scan(tx.QueryRowContext(ctx, `UPDATE stickers SET
 title=CASE WHEN title='表情包' AND ?2<>'' THEN ?2 ELSE title END,
 description=CASE WHEN description='' THEN ?3 ELSE description END,
 is_describing=?4,attempt_count=attempt_count+1,next_attempt_at=?5
 WHERE sticker_id=?1 AND is_describing=1 AND attempt_count=?6 AND deleted_at IS NULL RETURNING `+columns, initial.ID, title, description, !retry.IsZero(), common.TimeBind(retry), initial.Attempts))
		if errors.Is(err, data.ErrNotFound) {
			return nil
		}
		if err == nil && !v.Describing {
			return transaction.FinishStickerDescription(ctx, tx, v.Sticker)
		}
		return err
	})
	if err == nil && retry.IsZero() {
		s.notify()
	}
	return err
}

func (s *StickerStore) SendSticker(ctx context.Context, w workdata.Work, id string) error {
	return s.change(ctx, &w, func(tx *common.Tx) error {
		ref, err := transaction.StickerReference(ctx, tx, id)
		if err != nil {
			return err
		}
		var sent bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM run_events e JOIN active_messages m USING(event_seq)
 WHERE e.work_id=? AND m.role='assistant' AND e.payload_json->>'$.data.text'=?)`, w.ID, data.Token(id)).Scan(&sent); err != nil || sent {
			return err
		}
		messageID, err := transaction.AppendCardMessage(ctx, tx, w.SessionID, w.ID, chat.Message{Role: "assistant", Text: data.Token(id), Cards: []chat.Card{ref}})
		if err != nil {
			return err
		}
		return transaction.NotifyAssistantMessage(ctx, tx, w.SessionID, messageID)
	})
}
