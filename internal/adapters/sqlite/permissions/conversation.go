package permissions

import (
	"context"
	"database/sql"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	w "github.com/dearsprout/sprout/internal/features/work/contract"
	p "github.com/dearsprout/sprout/internal/security/review/permission"
	"slices"
)

func (s *PermissionsStore) ReadConversation(ctx context.Context, work w.Work, refresh bool) (p.ConversationSnapshot, error) {
	tx, err := s.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return p.ConversationSnapshot{}, err
	}
	defer tx.Rollback()
	var through int64
	if refresh {
		through = -1
	}
	return readConversation(ctx, tx, work, through)
}

// Bind the cutoff to actual chat events, including an admitted ASR turn,
// in-flight additions and the user's answer. A delegate's brief is never
// evidence. Track newer session inputs separately to detect review races.
func readConversation(ctx context.Context, tx *common.Tx, work w.Work, through int64) (out p.ConversationSnapshot, err error) {
	if work.BackgroundCommand() {
		out.Source, out.Creator, out.Task, out.WatcherOutput = work.CommandSource, work.CommandCreator, work.Text, string(work.WatcherEvidence)
		// Use only original foreground input and user additions bound to the creator.
		rows, err := tx.QueryContext(ctx, `WITH input(seq) AS (
 SELECT m.event_seq FROM work_executions x JOIN active_messages m ON m.message_id=x.input_message_id WHERE x.work_id=?1
 UNION SELECT r.event_seq FROM run_events r WHERE r.work_id=?1)
 SELECT m.event_seq,m.role,m.body FROM input i JOIN active_messages m ON m.event_seq=i.seq
 JOIN active_session_events se ON se.event_seq=i.seq JOIN chat_events e ON e.event_seq=i.seq
 JOIN active_work_items w ON w.work_id=?1 AND w.session_id=se.session_id
 WHERE w.kind='chat' AND m.role='user' AND e.visibility='visible' AND e.kind='message'
 AND NOT coalesce(w.metadata_json->>'scheduled',0) AND NOT coalesce(w.metadata_json->>'backgroundSilent',0)
 AND trim(m.body)<>'' AND `+transaction.ForegroundMessage+` ORDER BY i.seq LIMIT 12`, work.CommandCreator)
		if err != nil {
			return out, err
		}
		defer rows.Close()
		for rows.Next() {
			var t p.Turn
			if err := rows.Scan(&out.Through, &t.Role, &t.Text); err != nil {
				return out, err
			}
			out.Turns = append(out.Turns, t)
		}
		return out, rows.Err()
	}
	if work.ApprovalSubject().Unattended || !work.InteractiveChat() && work.DelegationRole != w.DelegationBrowser {
		return
	}
	err = tx.QueryRowContext(ctx, transaction.ApprovalLineage+`, inputs AS (
 SELECT m.event_seq FROM lineage l JOIN work_executions x ON x.work_id=l.id
 JOIN active_messages m ON m.message_id=x.input_message_id
 UNION ALL SELECT r.event_seq FROM lineage l JOIN run_events r ON r.work_id=l.id
 UNION ALL SELECT m.event_seq FROM work_records r JOIN active_messages m ON m.message_id=r.payload_json->>'message'
 WHERE r.work_id=?1 AND r.domain GLOB 'voice_answer:*' AND r.payload_json->>'State'<>'closed'
 )
 SELECT coalesce((SELECT max(i.event_seq) FROM inputs i JOIN active_messages m USING(event_seq)
 JOIN active_session_events se USING(event_seq) WHERE se.session_id=?2 AND m.role='user'),0),
 coalesce((SELECT se.event_seq FROM active_session_events se JOIN active_messages m USING(event_seq)
 WHERE se.session_id=?2 AND m.role='user' AND `+transaction.ForegroundMessage+` ORDER BY se.event_seq DESC LIMIT 1),0)`, work.ID, work.SessionID).Scan(&out.Through, &out.Latest)
	if err != nil || out.Through == 0 {
		return
	}
	if through < 0 {
		through = out.Latest
	}
	out.Through = max(out.Through, through)
	rows, err := tx.QueryContext(ctx, `SELECT m.event_seq,m.role,m.body FROM active_session_events se
 JOIN active_messages m USING(event_seq) JOIN chat_events e USING(event_seq)
 WHERE se.session_id=?1 AND se.event_seq<=?2 AND e.visibility='visible' AND e.kind='message'
 AND (m.role='assistant' OR m.role='user' AND `+transaction.ForegroundMessage+`) AND trim(m.body)<>''
 ORDER BY se.event_seq DESC LIMIT 12`, work.SessionID, out.Through)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var t p.Turn
		var seq int64
		if err = rows.Scan(&seq, &t.Role, &t.Text); err != nil {
			return out, err
		}
		// A deleted/hidden initiating message cannot inherit an earlier grant.
		if len(out.Turns) == 0 && seq != out.Through {
			return out, nil
		}
		t.Text = boundedTurn(t.Text)
		out.Turns = append(out.Turns, t)
	}
	slices.Reverse(out.Turns)
	return out, rows.Err()
}
