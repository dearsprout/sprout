package notification

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	notificationsdata "github.com/dearsprout/sprout/internal/features/notifications/contract"
	record "github.com/dearsprout/sprout/internal/shared/record"
	modernsqlite "modernc.org/sqlite"
)

func (s *NotificationStore) SetVoIPToken(ctx context.Context, id string, token []byte) error {
	id = strings.ToLower(id)
	if token == nil {
		_, err := s.Pool.ExecContext(ctx, `DELETE FROM ios_voip_tokens WHERE installation_id=?`, id)
		return err
	}
	if len(token) == 0 || len(token) > notificationsdata.MaxTokenBytes {
		return record.ErrInvalid
	}
	_, err := s.Pool.ExecContext(ctx, `INSERT INTO ios_voip_tokens(installation_id,device_token) VALUES(?,?)
 ON CONFLICT(installation_id) DO UPDATE SET device_token=excluded.device_token,updated_at=utc_now()`, id, token)
	var constraint *modernsqlite.Error
	if errors.As(err, &constraint) && constraint.Code() == 2067 {
		return record.ErrConflict
	}
	return err
}

func (s *NotificationStore) VoIPTargets(ctx context.Context) ([]notificationsdata.Phone, error) {
	rows, err := s.Pool.QueryContext(ctx, `SELECT installation_id,device_token,updated_at FROM ios_voip_tokens`)
	if err != nil {
		return nil, err
	}
	return common.CollectRows(rows, func(row common.Scanner) (notificationsdata.Phone, error) {
		var p notificationsdata.Phone
		err := row.Scan(&p.InstallationID, &p.Token, common.TimeInto(&p.Registered))
		return p, err
	})
}

func (s *NotificationStore) InvalidateVoIP(ctx context.Context, p notificationsdata.Phone) error {
	_, err := s.Pool.ExecContext(ctx, `DELETE FROM ios_voip_tokens WHERE installation_id=? AND device_token=? AND updated_at=?`, p.InstallationID, p.Token, common.TimeBind(p.Registered))
	return err
}

// A background fetch has no visible alert and uses the ordinary token even
// when alert delivery is disabled. Foreground phones already poll the queue.
func (s *NotificationStore) AlarmWakeTarget(ctx context.Context, id string) ([]byte, error) {
	var token []byte
	err := s.Pool.QueryRowContext(ctx, `SELECT device_token FROM ios_notification_settings
 WHERE installation_id=? AND (foreground_expires_at IS NULL OR foreground_expires_at<=utc_now())`, id).Scan(&token)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return token, err
}
