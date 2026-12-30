package chat

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	memorydata "github.com/dearsprout/sprout/internal/features/memory/contract"
)

const visibleMemory = ` FROM active_session_events se
 JOIN active_session_settings s ON s.session_id=se.session_id
 JOIN active_sessions a ON a.session_id=se.session_id
 JOIN active_messages m ON m.event_seq=se.event_seq
 JOIN chat_events e ON e.event_seq=m.event_seq
 LEFT JOIN run_events re ON re.event_seq=m.event_seq
 WHERE a.archived_at IS NULL AND s.kind IN ('chat','side_chat')
 AND e.visibility='visible' AND m.role IN ('user','assistant')
 AND (m.body<>'' OR e.payload_json->>'$.data.cards[0].kind' IS NOT 'browser_run')

 AND NOT EXISTS (SELECT 1 FROM voice_turns v WHERE v.message_id=m.message_id AND v.metadata_json->>'status'='streaming')`

func (s *ChatStore) MemoryHeads(ctx context.Context) ([]memorydata.MemoryHead, error) {
	rows, err := s.Pool.QueryContext(ctx, `WITH latest AS (
 SELECT se.session_id,s.is_primary,max(m.event_seq) AS seq`+visibleMemory+`
 GROUP BY se.session_id,s.is_primary)
 SELECT l.session_id,l.is_primary,l.seq,m.created_at,
 EXISTS(SELECT 1 FROM active_work_items w WHERE w.terminalized_at IS NULL AND w.session_id=l.session_id)
 FROM latest l JOIN active_messages m ON m.event_seq=l.seq ORDER BY l.seq`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var heads []memorydata.MemoryHead
	for rows.Next() {
		var h memorydata.MemoryHead
		if err := rows.Scan(&h.Session, &h.Primary, &h.Seq, common.TimeInto(&h.At), &h.Busy); err != nil {
			return nil, err
		}
		heads = append(heads, h)
	}
	return heads, rows.Err()
}

func (s *ChatStore) MemoryMessages(ctx context.Context, q memorydata.MemoryWindow) ([]memorydata.MemoryMessage, error) {
	query := `SELECT m.event_seq,m.created_at,se.session_id,m.role,
 CASE WHEN instr(re.payload_json->>'$.data.text','[[') THEN m.body ELSE COALESCE(NULLIF(re.payload_json->>'$.data.text',''),m.body,'') END` + visibleMemory + ` AND m.event_seq>?`
	args := []any{q.After}
	if q.Session != "" {
		query += " AND se.session_id=?"
		args = append(args, q.Session)
	}
	if !q.From.IsZero() {
		query += " AND m.created_at>=? AND m.created_at<?"
		args = append(args, common.TimeBind(q.From), common.TimeBind(q.Until))
	}
	order := " ORDER BY m.event_seq LIMIT 256"
	if q.Latest {
		order = " ORDER BY m.event_seq DESC LIMIT 64"
	}
	rows, err := s.Pool.QueryContext(ctx, query+order, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []memorydata.MemoryMessage
	for rows.Next() {
		var m memorydata.MemoryMessage
		if err := rows.Scan(&m.Seq, common.TimeInto(&m.At), &m.Session, &m.Role, &m.Text); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	if q.Latest {
		slices.Reverse(out)
	}
	return out, rows.Err()
}

func (s *ChatStore) MemoryProgress(ctx context.Context) (memorydata.MemoryProgress, error) {
	var p memorydata.MemoryProgress
	var raw []byte
	err := s.Pool.QueryRowContext(ctx, "SELECT settings_json FROM assistant_settings WHERE setting_id='assistant.maintenance'").Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return p, nil
	}
	if err == nil {
		err = json.Unmarshal(raw, &p)
	}
	return p, err
}

func (s *ChatStore) SaveMemoryProgress(ctx context.Context, p memorydata.MemoryProgress) error {
	return s.Write(ctx, func(tx *common.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO assistant_settings(setting_id,settings_json) VALUES('assistant.maintenance',?)
   ON CONFLICT(setting_id) DO UPDATE SET settings_json=excluded.settings_json,updated_at=utc_now()`, common.JsonBind(p))
		return err
	})
}
