package work

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

// PinWorkPrompts is first-writer-wins, protected by the current work lease.
// Several stages/retries of a work item always use the same immutable payload.
func (s *WorkStore) PinWorkPrompts(ctx context.Context, work workdata.Work, candidate json.RawMessage) (json.RawMessage, error) {
	if err := s.Rules.Prompts.Validate(candidate); err != nil {
		return nil, err
	}
	var saved json.RawMessage
	err := s.Write(ctx, func(tx *common.Tx) error {
		if _, err := transaction.AssertLease(ctx, tx, work); err != nil {
			return err
		}
		var sessionID string
		if err := tx.QueryRowContext(ctx, `SELECT session_id FROM active_work_items WHERE work_id=?1`, work.ID).Scan(&sessionID); err != nil {
			return err
		}
		if sessionID != work.SessionID {
			return recorderr.ErrNotFound
		}
		if err := transaction.BindSnapshot(ctx, tx, work.ID, candidate); err != nil {
			return err
		}
		var err error
		saved, err = common.BoundSnapshot(ctx, tx, work.ID, &work.SessionID)
		return err
	})
	return saved, err
}

// ExtendWorkPrompts pins newly required blocks once, before dispatch. Other work
// may share the old snapshot, so advance only the observed binding under lease.
func (s *WorkStore) ExtendWorkPrompts(ctx context.Context, w workdata.Work, previous, candidate json.RawMessage) error {
	if err := s.Rules.Prompts.Validate(candidate); err != nil {
		return recorderr.ErrInvalid
	}
	prior := common.SHA256Hex(previous)
	return s.Write(ctx, func(tx *common.Tx) error {
		if _, err := transaction.AssertLease(ctx, tx, w); err != nil {
			return err
		}
		revision, err := common.StoreSnapshot(ctx, tx, candidate)
		if err != nil {
			return err
		}
		tag, err := tx.ExecContext(ctx, `UPDATE work_items SET snapshot_id=?1
 WHERE work_id=?2 AND snapshot_id=?3 AND EXISTS (
 SELECT 1 FROM active_work_items WHERE work_id=?2 AND session_id=?4)`, revision, w.ID, prior, w.SessionID)
		if err != nil {
			return err
		}
		if common.Affected(tag) != 1 {
			return recorderr.ErrConflict
		}
		return nil
	})
}

func (s *WorkStore) WorkPrompts(ctx context.Context, sessionID, workID string) (json.RawMessage, error) {
	raw, err := common.BoundSnapshot(ctx, s.Pool, workID, &sessionID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return raw, err
}

// SetAdmissionSnapshot installs an in-memory source. The transaction never opens definition files.
func (s *WorkStore) SetAdmissionSnapshot(source func() json.RawMessage) {
	s.ContextMu.Lock()
	defer s.ContextMu.Unlock()
	s.Admission = source
}
