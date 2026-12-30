package permissions

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"unicode/utf8"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	w "github.com/dearsprout/sprout/internal/features/work/contract"
	p "github.com/dearsprout/sprout/internal/security/review/permission"
)

// Only the exact pending question can be paired with a recorded answer.
func (s *PermissionsStore) ReadVoiceEvidence(ctx context.Context, work w.Work, a p.Action, key string) (p.VoiceEvidence, error) {
	var out p.VoiceEvidence
	tx, err := s.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return out, err
	}
	defer tx.Rollback()
	if _, err = transaction.AssertLease(ctx, tx, work); err != nil {
		return out, err
	}

	err = tx.QueryRowContext(ctx, transaction.ApprovalLineage+`SELECT v.work_id FROM lineage l
 JOIN voice_tasks v ON v.work_id=l.id JOIN work_executions x ON x.work_id=l.id
 JOIN voice_turns t ON t.message_id=x.input_message_id AND t.call_id=v.call_id
 JOIN active_messages m ON m.message_id=t.message_id JOIN chat_events e USING(event_seq)
 WHERE v.call_id=?3 AND m.role='user' AND e.visibility='visible'`, work.ID, work.SessionID, a.VoiceCallID).Scan(&out.Root)
	if errors.Is(err, sql.ErrNoRows) {
		return out, nil
	}
	if err != nil {
		return out, err
	}

	rows, err := tx.QueryContext(ctx, `SELECT r.payload_json,coalesce((
 SELECT group_concat(q.body,' ' ORDER BY q.event_seq) FROM voice_turns t JOIN active_messages q USING(message_id) JOIN chat_events qe ON qe.event_seq=q.event_seq
 WHERE t.call_id=?2 AND t.response_id=r.payload_json->>'response' AND q.role='assistant' AND qe.visibility='visible'), '')
 FROM work_records r JOIN active_messages m ON m.message_id=r.payload_json->>'message'
 JOIN chat_events e USING(event_seq) WHERE r.work_id=?1 AND r.domain GLOB 'voice_answer:*'
 AND r.payload_json->>'CallID'=?2 AND m.role='user' AND e.visibility='visible'
 ORDER BY m.event_seq`, work.ID, a.VoiceCallID)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var rec struct {
			p.VoiceQuestion
			Interrupted bool
			State       string
		}
		var raw, question string
		if err = rows.Scan(&raw, &question); err != nil {
			return out, err
		}
		if err = json.Unmarshal([]byte(raw), &rec); err != nil {
			return out, err
		}
		if rec.OperationKey == key {
			out.Asked++
		}
		if rec.State == "closed" {
			continue
		}
		if rec.ActionKey == a.Key && rec.Digest == a.Digest && rec.OperationKey == key && rec.State == "pending" {
			out.Answered = true
			out.Revision = rec.Revision
			out.Review.Question = boundedTurn(question)
			out.Review.QuestionInterrupted = rec.Interrupted
		}
	}
	return out, rows.Err()
}

func boundedTurn(s string) string {
	if utf8.RuneCountInString(s) <= 1200 {
		return s
	}
	r := []rune(s)
	return string(r[:600]) + "…[中间已截断]…" + string(r[len(r)-580:])
}
