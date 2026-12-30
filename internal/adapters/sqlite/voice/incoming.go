package voice

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	voice "github.com/dearsprout/sprout/internal/features/voice/contract"
	work "github.com/dearsprout/sprout/internal/features/work/contract"
	record "github.com/dearsprout/sprout/internal/shared/record"
)

const incomingFields = `incoming_id,session_id,reason,body,status,expires_at,coalesce(call_id,'')`

func readIncoming(row common.Scanner) (voice.Incoming, error) {
	var c voice.Incoming
	err := row.Scan(&c.ID, &c.SessionID, &c.Reason, &c.Content, &c.Status, common.TimeInto(&c.ExpiresAt), &c.CallID)
	c.ExpiresAt = c.ExpiresAt.UTC()
	return c, transaction.Missing(err)
}

func incomingEvent(ctx context.Context, tx *common.Tx, c voice.Incoming) error {
	kind := "voice.incoming_ended"
	if c.Status == voice.Ringing {
		kind = "voice.incoming"
	}
	raw, err := json.Marshal(map[string]any{"kind": kind, "incoming_id": c.ID, "status": c.Status, "expires_at": c.ExpiresAt})
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO activity_events(session_id,payload_json) VALUES(?,?)`, c.SessionID, string(raw))
	return err
}

func (s *VoiceStore) OfferIncoming(ctx context.Context, w work.Work, key string, opening voice.Opening, status string) (voice.Incoming, bool, error) {
	var c voice.Incoming
	created := false
	err := s.Write(ctx, func(tx *common.Tx) error {
		if err := transaction.CheckDeviceWork(ctx, tx, w); err != nil {
			return err
		}
		var err error
		c, err = readIncoming(tx.QueryRowContext(ctx, `SELECT `+incomingFields+` FROM active_voice_incoming_calls WHERE effect_id=? AND work_id=?`, key, w.ID))
		if err == nil {
			if c.Content != opening.Content || c.Reason != opening.Reason {
				return record.ErrConflict
			}
			return nil
		}
		if !errors.Is(err, record.ErrNotFound) {
			return err
		}
		if err := closeRinging(ctx, tx, false); err != nil {
			return err
		}
		c, err = readIncoming(tx.QueryRowContext(ctx, `INSERT INTO voice_incoming_calls
   (session_id,work_id,effect_id,reason,body,status,expires_at,ended_at)
   SELECT ?1,?2,?3,?4,?5,st,?7,CASE WHEN st<>'ringing' THEN utc_now() END
   FROM (SELECT CASE WHEN EXISTS (SELECT 1 FROM active_voice_incoming_calls WHERE status='ringing') THEN 'missed' ELSE ?6 END AS st)
   RETURNING `+incomingFields, w.SessionID, w.ID, key, opening.Reason, opening.Content, status, common.TimeBind(time.Now().Add(voice.RingDuration))))
		if err != nil {
			return err
		}
		created = true
		if c.Status == voice.Ringing {
			return incomingEvent(ctx, tx, c)
		}
		return nil
	})
	return c, created, err
}

// A single conditional update elects the answerer. Late responses settle
// the timeout instead and never obtain a usable media ticket.
func settleIncoming(ctx context.Context, tx *common.Tx, id, status, call string) (voice.Incoming, error) {
	c, err := readIncoming(tx.QueryRowContext(ctx, `UPDATE voice_incoming_calls
 SET (status,call_id,ended_at)=(SELECT CASE WHEN expired THEN 'missed' ELSE ?2 END,
 CASE WHEN NOT expired THEN NULLIF(?3,'') END,utc_now() FROM (SELECT expires_at<=utc_now() AS expired))
 WHERE incoming_id=?1 AND status='ringing' RETURNING `+incomingFields, id, status, call))
	if errors.Is(err, record.ErrNotFound) {
		return c, voice.ErrConflict
	}
	if err != nil {
		return c, err
	}
	return c, incomingEvent(ctx, tx, c)
}

func (s *VoiceStore) SettleIncoming(ctx context.Context, id, status, call string) (voice.Incoming, error) {
	var c voice.Incoming
	err := s.Write(ctx, func(tx *common.Tx) error {
		var err error
		c, err = settleIncoming(ctx, tx, id, status, call)
		return err
	})
	return c, err
}

func closeRinging(ctx context.Context, tx *common.Tx, restart bool) error {
	var id string
	err := tx.QueryRowContext(ctx, `SELECT coalesce((SELECT incoming_id FROM active_voice_incoming_calls
 WHERE status='ringing' AND (? OR expires_at<=utc_now())), '')`, restart).Scan(&id)
	if err != nil || id == "" {
		return err
	}
	_, err = settleIncoming(ctx, tx, id, voice.Cancelled, "")
	return err
}

func (s *VoiceStore) RecoverIncoming(ctx context.Context) error {
	return s.Write(ctx, func(tx *common.Tx) error { return closeRinging(ctx, tx, true) })
}

func (s *VoiceStore) Incoming(ctx context.Context, id string) (voice.Incoming, error) {
	return readIncoming(s.Pool.QueryRowContext(ctx, `SELECT `+incomingFields+` FROM active_voice_incoming_calls WHERE incoming_id=?`, id))
}

func (s *VoiceStore) IncomingReceipt(ctx context.Context, w work.Work, key string) (voice.Incoming, bool, error) {
	c, err := readIncoming(s.Pool.QueryRowContext(ctx, `SELECT `+incomingFields+` FROM active_voice_incoming_calls WHERE effect_id=? AND work_id=? AND session_id=?`, key, w.ID, w.SessionID))
	if errors.Is(err, record.ErrNotFound) {
		return c, false, nil
	}
	return c, err == nil, err
}
