package voice

import (
	"context"
	"strings"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	workstore "github.com/dearsprout/sprout/internal/adapters/sqlite/work"
	stickerdata "github.com/dearsprout/sprout/internal/features/stickers/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

// SpeechReply exposes only the originating foreground chat's visible final reply.
func (s *VoiceStore) SpeechReply(ctx context.Context, session, id string) (workdata.Work, error) {
	if e := s.CheckVoiceSession(ctx, session); e != nil {
		return workdata.Work{}, e
	}
	w, e := (&workstore.WorkStore{DB: s.DB}).WorkByID(ctx, session, id)
	if e != nil {
		return w, e
	}
	if w.Kind != workdata.KindChat || w.ParentID != "" || w.Scheduled || !strings.HasPrefix(id, "voice-") {
		return workdata.Work{}, recorderr.ErrNotFound
	}
	if w.State == "completed" && strings.TrimSpace(w.Result) == "" {
		_, w.Result, e = transaction.LastArtifactMessage(ctx, s.Pool, session, id)
		return w, e
	}
	if w.State == "completed" {
		var visible string

		e = s.Pool.QueryRowContext(ctx, `SELECT e.visibility
   FROM active_session_events se JOIN chat_events e USING(event_seq) JOIN active_messages m USING(event_seq)
   WHERE se.session_id=?1 AND e.payload_json->>'workId'=?2 AND m.role='assistant' AND (m.body=?3 OR e.payload_json->>'$.data.text'=?3) ORDER BY e.event_seq DESC LIMIT 1`, session, id, w.Result).Scan(&visible)
		if e != nil {
			return workdata.Work{}, transaction.Missing(e)
		}
		if visible != "visible" {
			return workdata.Work{}, recorderr.ErrNotFound
		}
	}
	w.Result = stickerdata.PlainText(w.Result, nil)
	return w, nil
}
