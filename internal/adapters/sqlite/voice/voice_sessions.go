package voice

import (
	"context"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func (s *VoiceStore) CheckVoiceSession(ctx context.Context, id string) error {
	var open bool
	if err := s.Pool.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM active_sessions a JOIN active_session_settings p USING(session_id)
		WHERE a.session_id=?1 AND a.archived_at IS NULL)`, id).Scan(&open); err != nil {
		return err
	}
	if !open {
		return recorderr.ErrNotFound
	}
	return nil
}
