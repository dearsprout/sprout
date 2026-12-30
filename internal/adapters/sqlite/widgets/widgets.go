// Package widgets persists fragments separately from chat references.
package widgets

import (
	"context"
	"database/sql"
	"errors"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	data "github.com/dearsprout/sprout/internal/features/widgets/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/shared/record"
)

type WidgetStore struct{ *common.DB }

func (s *WidgetStore) Widget(ctx context.Context, session, id string) (data.Widget, error) {
	var w data.Widget
	err := s.Pool.QueryRowContext(ctx, `SELECT widget_id,session_id,kind,html,display_text,fallback_text,state_json,revision,created_at,updated_at
		FROM active_widgets WHERE session_id=? AND widget_id=?`, session, id).Scan(&w.ID, &w.SessionID, &w.Kind, &w.HTML, &w.DisplayText, &w.FallbackText,
		(*[]byte)(&w.Value), &w.Version, common.TimeInto(&w.CreatedAt), common.TimeInto(&w.UpdatedAt))
	return w, transaction.Missing(err)
}

func (s *WidgetStore) WidgetState(ctx context.Context, session, id string) (data.State, error) {
	var st data.State
	err := s.Pool.QueryRowContext(ctx, "SELECT state_json,revision FROM active_widgets WHERE session_id=? AND widget_id=?", session, id).Scan((*[]byte)(&st.Value), &st.Version)
	return st, transaction.Missing(err)
}

func (s *WidgetStore) UpdateWidgetState(ctx context.Context, session, id string, next data.State) (data.State, error) {
	err := s.Write(ctx, func(tx *common.Tx) error {
		err := tx.QueryRowContext(ctx, `UPDATE widgets SET state_json=?,revision=revision+1,updated_at=utc_now()
			WHERE session_id=? AND widget_id=? AND revision=? RETURNING revision`, string(next.Value), session, id, next.Version).Scan(&next.Version)
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		var exists bool
		if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM active_widgets WHERE session_id=? AND widget_id=?)", session, id).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			return record.ErrNotFound
		}
		return record.ErrConflict
	})
	return next, err
}

func (s *WidgetStore) CreateWidget(ctx context.Context, work workdata.Work, w data.Widget, sourceID string, present bool) error {
	return s.Write(ctx, func(tx *common.Tx) error {
		if _, err := transaction.AssertLease(ctx, tx, work); err != nil {
			return err
		}
		// HTML is immutable. Copy the mutable state under the write lock so a
		// concurrent interaction during editing is included in the new card.
		state, version := "{}", int64(0)
		if sourceID != "" {
			if err := tx.QueryRowContext(ctx, "SELECT state_json,revision FROM active_widgets WHERE session_id=? AND widget_id=?", work.SessionID, sourceID).Scan(&state, &version); err != nil {
				return transaction.Missing(err)
			}
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO widgets(widget_id,session_id,kind,html,display_text,fallback_text,state_json,revision)
			VALUES (?,?,?,?,?,?,?,?) ON CONFLICT(widget_id) DO NOTHING`, w.ID, work.SessionID, w.Kind, w.HTML, w.DisplayText, w.FallbackText, state, version)
		if err != nil || !present {
			return err
		}
		return presentWidget(ctx, tx, work, w.ID)
	})
}

func (s *WidgetStore) PresentWidget(ctx context.Context, work workdata.Work, id string) error {
	return s.Write(ctx, func(tx *common.Tx) error {
		if _, err := transaction.AssertLease(ctx, tx, work); err != nil {
			return err
		}
		return presentWidget(ctx, tx, work, id)
	})
}

func presentWidget(ctx context.Context, tx *common.Tx, work workdata.Work, id string) error {
	text, refs, err := transaction.WidgetReferences(ctx, tx, work, data.Token(id))
	// An empty result is an already committed presentation.
	if err != nil || text == "" {
		return err
	}
	if len(refs) == 0 {
		return record.ErrNotFound
	}
	_, err = transaction.AppendCardMessage(ctx, tx, work.SessionID, work.ID, chatdata.Message{Role: "assistant", Text: text, Cards: refs})
	return err
}

func (s *WidgetStore) WidgetReceipt(ctx context.Context, work workdata.Work, id string, presented bool) (bool, error) {
	var found bool
	err := s.Pool.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM active_widgets w WHERE w.session_id=?2 AND w.widget_id=?3
		AND (NOT ?4 OR `+transaction.WidgetShown+`))`, work.ID, work.SessionID, id, presented).Scan(&found)
	return found, err
}
