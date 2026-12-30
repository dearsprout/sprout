package schedules

import (
	"context"
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	alarmsdata "github.com/dearsprout/sprout/internal/features/alarms/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	"strings"
	"time"
)

func (s *SchedulesStore) RegisterIOSInstallation(ctx context.Context, id string, digest [32]byte, auth alarmsdata.Authorization) (alarmsdata.Installation, error) {
	id = strings.ToLower(id)
	var out alarmsdata.Installation
	if !alarmsdata.ValidID(id) || !auth.Valid() {
		return out, recorderr.ErrInvalid
	}
	err := s.Pool.QueryRowContext(ctx, `INSERT INTO ios_installations (installation_id,token_sha256,alarmkit_authorization)
		VALUES(?1,?2,?3) ON CONFLICT(installation_id) DO UPDATE
		SET alarmkit_authorization=excluded.alarmkit_authorization,updated_at=utc_now()
		WHERE ios_installations.token_sha256=excluded.token_sha256
		RETURNING installation_id,alarmkit_authorization,updated_at`, id, common.SHA256Bind(digest[:]), auth).
		Scan(&out.ID, &out.Authorization, common.TimeInto(&out.UpdatedAt))
	if errors.Is(err, sql.ErrNoRows) {
		return out, alarmsdata.ErrInstallation
	}
	out.UpdatedAt = out.UpdatedAt.UTC()
	return out, err
}

func (s *SchedulesStore) VerifyIOSInstallation(ctx context.Context, id string, digest [32]byte) error {
	id = strings.ToLower(id)
	if !alarmsdata.ValidID(id) {
		return alarmsdata.ErrInstallation
	}
	var expected []byte
	err := s.Pool.QueryRowContext(ctx, "SELECT unhex(token_sha256) FROM ios_installations WHERE installation_id=?1", id).Scan(&expected)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && subtle.ConstantTimeCompare(expected, digest[:]) != 1) {
		return alarmsdata.ErrInstallation
	}
	return err
}

const (
	alarmExecutionWindow = 5 * time.Minute
	alarmCommandSelect   = `SELECT c.command_id,a.alarm_id,c.revision,c.kind,a.title,a.schedule_json,
		c.status,c.expires_at,c.updated_at,c.expected_fire_at,
		confirmed.status,confirmed.revision,confirmed.updated_at,confirmed.expected_fire_at,a.installation_id
		FROM active_alarm_commands c JOIN alarms a USING(alarm_id)
 LEFT JOIN active_alarm_commands confirmed ON confirmed.command_id=(SELECT earlier.command_id FROM active_alarm_commands earlier WHERE earlier.alarm_id=a.alarm_id AND earlier.revision<=c.revision AND earlier.status IN ('scheduled','cancelled') ORDER BY earlier.revision DESC LIMIT 1)`
)

type alarmRecord struct {
	alarmsdata.Command
	schedule      alarmsdata.Schedule
	lastConfirmed *alarmsdata.Confirmation
	installation  string
	created       bool
}

func readAlarmCommand(row common.Scanner) (alarmRecord, error) {
	var out alarmRecord
	var expected *time.Time
	var confirmedState *string
	var confirmedRevision *int64
	var confirmedAt, confirmedFireAt *time.Time
	err := row.Scan(&out.ID, &out.AlarmID, &out.Revision, &out.Action, &out.Title, common.JsonInto(&out.schedule), &out.State, common.TimeInto(&out.ExpiresAt), common.TimeInto(&out.UpdatedAt), common.NullableTimeInto(&expected), &confirmedState, &confirmedRevision, common.NullableTimeInto(&confirmedAt), common.NullableTimeInto(&confirmedFireAt), &out.installation)
	if err != nil {
		return out, transaction.Missing(err)
	}
	out.ExpiresAt, out.UpdatedAt = out.ExpiresAt.UTC(), out.UpdatedAt.UTC()
	if expected != nil {
		out.ExpectedFireAt = expected.UTC()
	}
	if out.Action == alarmsdata.Create {
		out.Schedule = &out.schedule
	}

	if confirmedState != nil {
		out.lastConfirmed = &alarmsdata.Confirmation{
			State: alarmsdata.State(*confirmedState), Revision: *confirmedRevision, UpdatedAt: confirmedAt.UTC(),
		}
		if confirmedFireAt != nil {
			out.lastConfirmed.ExpectedFireAt = confirmedFireAt.UTC()
		}
	}
	return out, nil
}

func (r alarmRecord) visible(now time.Time) alarmsdata.Command {
	out := r.Command
	if r.Action == alarmsdata.Create && r.schedule.Kind == "timer" && !r.State.Final() && r.ExpiresAt.After(now) {
		remaining := r.schedule
		remaining.Seconds = min(remaining.Seconds, int64((r.ExpiresAt.Sub(now)+time.Second-1)/time.Second))
		out.Schedule = &remaining
	}
	if r.Action == alarmsdata.Cancel && !r.State.Final() {
		// This deadline belongs to the current fetch, not the cancellation intent.
		out.ExpiresAt = now.Add(alarmExecutionWindow)
		if (r.State == alarmsdata.Submitted || r.State == alarmsdata.Received) && now.Sub(r.UpdatedAt) >= 20*time.Second {
			out.State = alarmsdata.Unknown
		}
		return out
	}
	switch r.State {
	case alarmsdata.Submitted:
		if !now.Before(r.ExpiresAt) {
			out.State = alarmsdata.Expired
		} else if now.Sub(r.UpdatedAt) >= 20*time.Second {
			out.State = alarmsdata.Unknown
		}
	case alarmsdata.Received, alarmsdata.AwaitingAuthorization:
		if !now.Before(r.ExpiresAt) {
			out.State = alarmsdata.Unknown
			out.ReconcileOnly = true
		} else if r.State == alarmsdata.Received && now.Sub(r.UpdatedAt) >= 20*time.Second {
			out.State = alarmsdata.Unknown
		}
	case alarmsdata.Unknown:
		out.ReconcileOnly = true
	}
	return out
}

func (r alarmRecord) alarm(now time.Time) alarmsdata.Alarm {
	current := r.visible(now)
	return alarmsdata.Alarm{
		InstallationID: r.installation, NewCommand: r.created, ID: r.AlarmID, Title: r.Title, Schedule: r.schedule, Revision: r.Revision,
		CommandID: r.ID, Action: r.Action, State: current.State, UpdatedAt: r.UpdatedAt, ExpectedFireAt: r.ExpectedFireAt,
		LastConfirmed: r.lastConfirmed,
		NeedsVerification: current.State == alarmsdata.Unknown || (current.Action == alarmsdata.Cancel && current.State != alarmsdata.Cancelled) ||
			(current.State == alarmsdata.Scheduled && !r.ExpectedFireAt.IsZero() && !now.Before(r.ExpectedFireAt)),
	}
}

func (s *SchedulesStore) IOSAlarms(ctx context.Context, id string) ([]alarmsdata.Alarm, error) {
	id = strings.ToLower(id)
	rows, err := s.Pool.QueryContext(ctx, alarmCommandSelect+` WHERE a.installation_id=?1 AND c.revision=a.revision
		ORDER BY c.updated_at DESC,c.command_id LIMIT 200`, id)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	return common.CollectRows(rows, func(row common.Scanner) (alarmsdata.Alarm, error) {
		item, err := readAlarmCommand(row)
		return item.alarm(now), err
	})
}

func (s *SchedulesStore) IOSAlarmCommands(ctx context.Context, id string) ([]alarmsdata.Command, error) {
	id = strings.ToLower(id)
	rows, err := s.Pool.QueryContext(ctx, alarmCommandSelect+` WHERE a.installation_id=?1 AND c.revision=a.revision
		AND (c.status IN ('received','awaitingAuthorization','unknown')
			OR (c.status='submitted' AND (c.kind='cancel' OR c.expires_at>utc_now()))
			OR (c.status='expired' AND c.kind='cancel'))
		ORDER BY (c.kind='cancel') DESC,(c.expires_at>utc_now() AND c.status<>'unknown') DESC,c.updated_at,c.command_id LIMIT 128`, id)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	return common.CollectRows(rows, func(row common.Scanner) (alarmsdata.Command, error) {
		item, err := readAlarmCommand(row)
		return item.visible(now), err
	})
}

func alarmTarget(ctx context.Context, tx *common.Tx, installation string) (alarmsdata.Installation, error) {
	var target alarmsdata.Installation
	err := tx.QueryRowContext(ctx, `SELECT i.installation_id,i.alarmkit_authorization
 FROM ios_installations i LEFT JOIN ios_notification_settings p USING(installation_id)
 WHERE (?1<>'' AND i.installation_id=?1) OR (?1='' AND i.alarmkit_authorization='authorized')
 ORDER BY coalesce(p.foreground_expires_at>utc_now(),0) DESC,i.updated_at DESC,i.installation_id LIMIT 1`, installation).Scan(&target.ID, &target.Authorization)
	if errors.Is(err, sql.ErrNoRows) {
		registered, err := tx.HasIOSInstallation(ctx)
		if err != nil {
			return target, err
		}
		if registered {
			return target, alarmsdata.ErrNoAuthorizedPhone
		}
		return target, alarmsdata.ErrNoPhone
	}
	return target, err
}

func (s *SchedulesStore) AlarmTarget(ctx context.Context, w workdata.Work) (alarmsdata.Installation, error) {
	var target alarmsdata.Installation
	err := s.Write(ctx, func(tx *common.Tx) error {
		if err := transaction.CheckDeviceWork(ctx, tx, w); err != nil {
			return err
		}
		var err error
		target, err = alarmTarget(ctx, tx, w.InstallationID)
		return err
	})
	return target, err
}

func priorAlarmCommand(ctx context.Context, tx *common.Tx, work workdata.Work, key, signature string) (alarmRecord, error) {
	var stored, alarmID string
	err := tx.QueryRowContext(ctx, `SELECT e.request_key,c.alarm_id FROM alarm_effects e
		JOIN active_alarm_commands c USING(command_id) WHERE e.effect_id=?1 AND e.work_id=?2`,
		key, work.ID).Scan(&stored, &alarmID)
	if err != nil {
		return alarmRecord{}, transaction.Missing(err)
	}
	if stored != signature {
		return alarmRecord{}, recorderr.ErrConflict
	}
	return readAlarmCommand(tx.QueryRowContext(ctx, alarmCommandSelect+" WHERE a.alarm_id=?1 AND c.revision=a.revision", alarmID))
}

func (s *SchedulesStore) CreateIOSAlarm(ctx context.Context, work workdata.Work, key, title string, schedule alarmsdata.Schedule) (alarmsdata.Alarm, error) {
	title = strings.TrimSpace(title)
	if !alarmsdata.ValidTitle(title) {
		return alarmsdata.Alarm{}, fmt.Errorf("%w: invalid alarm title", recorderr.ErrInvalid)
	}
	schedule.FireAt = schedule.FireAt.UTC()
	payload, err := json.Marshal(schedule)
	if err != nil {
		return alarmsdata.Alarm{}, err
	}
	signature := alarmsdata.Create + "\x1f" + title + "\x1f" + string(payload)
	var item alarmRecord
	err = s.Write(ctx, func(tx *common.Tx) error {
		if err := transaction.CheckDeviceWork(ctx, tx, work); err != nil {
			return err
		}
		var err error
		item, err = priorAlarmCommand(ctx, tx, work, key, signature)
		if !errors.Is(err, recorderr.ErrNotFound) {
			return err
		}
		target, err := alarmTarget(ctx, tx, work.InstallationID)
		if err != nil {
			return err
		}
		now := time.Now()
		if err := schedule.Validate(now); err != nil {
			return fmt.Errorf("%w: %s", recorderr.ErrInvalid, err)
		}
		var alarmID string
		if err := tx.QueryRowContext(ctx, `INSERT INTO alarms(installation_id,title,schedule_json)
			VALUES(?1,?2,?3) RETURNING alarm_id`, target.ID, title, string(payload)).Scan(&alarmID); err != nil {
			return err
		}
		expires := now.Add(7 * 24 * time.Hour)
		switch schedule.Kind {
		case "once":
			expires = schedule.FireAt
		case "timer":
			expires = now.Add(time.Duration(schedule.Seconds) * time.Second)
		}
		initial := alarmsdata.Submitted
		switch target.Authorization {
		case alarmsdata.UnsupportedAuthorization:
			initial = alarmsdata.Unsupported
		case alarmsdata.DeniedAuthorization:
			initial = alarmsdata.Denied
		}
		item, err = insertAlarmCommand(ctx, tx, work, key, signature, alarmID, 1, alarmsdata.Create, initial, expires)
		return err
	})
	return item.alarm(time.Now()), err
}

func (s *SchedulesStore) CancelIOSAlarm(ctx context.Context, work workdata.Work, key, id, title string) (alarmsdata.Alarm, error) {
	title = strings.TrimSpace(title)
	if (id == "") == (title == "") || (id != "" && !alarmsdata.ValidID(id)) || (title != "" && !alarmsdata.ValidTitle(title)) {
		return alarmsdata.Alarm{}, fmt.Errorf("%w: provide one alarm ID or exact title", recorderr.ErrInvalid)
	}
	id = strings.ToLower(id)
	signature := alarmsdata.Cancel + "\x1f" + id + "\x1f" + title
	var item alarmRecord
	err := s.Write(ctx, func(tx *common.Tx) error {
		if err := transaction.CheckDeviceWork(ctx, tx, work); err != nil {
			return err
		}
		var err error
		item, err = priorAlarmCommand(ctx, tx, work, key, signature)
		if !errors.Is(err, recorderr.ErrNotFound) {
			return err
		}
		target, err := alarmTarget(ctx, tx, work.InstallationID)
		if err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, alarmCommandSelect+`
			WHERE a.installation_id=?1 AND c.revision=a.revision AND (
				(?2<>'' AND a.alarm_id=?2) OR (?2='' AND a.title=?3 AND (
					c.status IN ('received','awaitingAuthorization','scheduled','unknown')
					OR (c.status='submitted' AND c.expires_at>utc_now())
					OR (c.kind='cancel' AND c.status<>'cancelled')
				))
			) LIMIT 2`, target.ID, id, title)
		if err != nil {
			return err
		}
		found, err := common.CollectRows(rows, func(row common.Scanner) (alarmRecord, error) { return readAlarmCommand(row) })
		if err != nil {
			return err
		}
		switch len(found) {
		case 0:
			return recorderr.ErrNotFound
		case 2:
			return alarmsdata.ErrAmbiguous
		}
		item = found[0]
		now := time.Now()
		if item.Action == alarmsdata.Cancel && (item.State == alarmsdata.Cancelled || !item.visible(now).State.Final()) {
			return recordAlarmEffect(ctx, tx, work.ID, key, signature, item.ID)
		}
		revision := item.Revision + 1
		if _, err := tx.ExecContext(ctx, "UPDATE alarms SET revision=?2 WHERE alarm_id=?1", item.AlarmID, revision); err != nil {
			return err
		}
		item, err = insertAlarmCommand(ctx, tx, work, key, signature, item.AlarmID, revision, alarmsdata.Cancel, alarmsdata.Submitted, now.Add(alarmExecutionWindow))
		return err
	})
	return item.alarm(time.Now()), err
}

func insertAlarmCommand(ctx context.Context, tx *common.Tx, work workdata.Work, key, signature, alarmID string,
	revision int64, action string, initial alarmsdata.State, expires time.Time) (alarmRecord, error) {
	var id string
	err := tx.QueryRowContext(ctx, `INSERT INTO alarm_commands
		(alarm_id,work_id,session_id,revision,kind,status,expires_at)
	VALUES(?1,?2,?3,?4,?5,?6,?7) RETURNING command_id`,
		alarmID, work.ID, work.SessionID, revision, action, initial, common.TimeBind(expires)).Scan(&id)
	if err != nil {
		return alarmRecord{}, err
	}
	if err := recordAlarmEffect(ctx, tx, work.ID, key, signature, id); err != nil {
		return alarmRecord{}, err
	}
	item, err := readAlarmCommand(tx.QueryRowContext(ctx, alarmCommandSelect+" WHERE c.command_id=?1", id))
	item.created = true
	return item, err
}

func recordAlarmEffect(ctx context.Context, tx *common.Tx, workID, key, signature, commandID string) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO alarm_effects(effect_id,work_id,request_key,command_id)
		VALUES(?1,?2,?3,?4)`, key, workID, signature, commandID)
	if err != nil {
		return err
	}
	return nil
}

func (s *SchedulesStore) ReceiptIOSAlarm(ctx context.Context, installationID, commandID string, input alarmsdata.Receipt) (alarmsdata.Command, error) {
	installationID = strings.ToLower(installationID)
	commandID = strings.ToLower(commandID)
	var item alarmRecord
	if !input.Valid() {
		return item.Command, recorderr.ErrInvalid
	}
	input.ExpectedFireAt = input.ExpectedFireAt.UTC().Truncate(time.Microsecond)
	err := s.Write(ctx, func(tx *common.Tx) error {
		// Lock the logical alarm as well as the command so a stale execution never
		// changes the projection after a later cancellation is committed.
		var latest int64
		err := tx.QueryRowContext(ctx, `SELECT a.revision FROM active_alarm_commands c JOIN alarms a USING(alarm_id)
			WHERE a.installation_id=?1 AND c.command_id=?2 `, installationID, commandID).Scan(&latest)
		if err != nil {
			return transaction.Missing(err)
		}
		item, err = readAlarmCommand(tx.QueryRowContext(ctx, alarmCommandSelect+" WHERE c.command_id=?1", commandID))
		if err != nil {
			return err
		}
		if item.Revision != input.Revision || item.Revision != latest {
			return recorderr.ErrConflict
		}
		now := time.Now()
		if item.Action == alarmsdata.Cancel && input.State == alarmsdata.Expired {
			input.State = alarmsdata.Unknown
		}
		if item.State == alarmsdata.Submitted &&
			(input.State != alarmsdata.Received || (item.Action == alarmsdata.Create && !now.Before(item.ExpiresAt))) {
			return recorderr.ErrConflict
		}
		if input.State == alarmsdata.Scheduled && item.Action != alarmsdata.Create ||
			input.State == alarmsdata.Cancelled && item.Action != alarmsdata.Cancel {
			return recorderr.ErrInvalid
		}
		if input.State == item.State {
			if !input.ExpectedFireAt.IsZero() && !item.ExpectedFireAt.Equal(input.ExpectedFireAt) {
				return recorderr.ErrConflict
			}
			return nil
		}
		if input.State == alarmsdata.Received || (input.State == alarmsdata.AwaitingAuthorization && item.State.Final()) {
			// Redelivered acknowledgements cannot roll back a known outcome.
			if item.State != alarmsdata.Submitted {
				return nil
			}
		}
		if item.State.Final() {
			return recorderr.ErrConflict
		}
		if item.Action == alarmsdata.Create && item.State == alarmsdata.Unknown && input.State == alarmsdata.AwaitingAuthorization {
			return recorderr.ErrConflict
		}
		expected := input.ExpectedFireAt.UTC()
		if input.State == alarmsdata.Scheduled {
			if item.schedule.Kind == "once" && expected.IsZero() {
				expected = item.schedule.FireAt
			}
			if item.schedule.Kind == "timer" && expected.IsZero() {
				return fmt.Errorf("%w: a confirmed timer requires expectedFireAt", recorderr.ErrInvalid)
			}
		}
		var value *time.Time
		if !expected.IsZero() {
			value = &expected
		}
		if _, err := tx.ExecContext(ctx, `UPDATE alarm_commands SET status=?2,expected_fire_at=?3,updated_at=utc_now()
			WHERE command_id=?1`, commandID, input.State, common.TimeBind(value)); err != nil {
			return err
		}
		item, err = readAlarmCommand(tx.QueryRowContext(ctx, alarmCommandSelect+" WHERE c.command_id=?1", commandID))
		return err
	})
	return item.visible(time.Now()), err
}
