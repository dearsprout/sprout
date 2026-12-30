package schedules_test

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	deliverydata "github.com/dearsprout/sprout/internal/features/delivery/contract"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	schedulesdata "github.com/dearsprout/sprout/internal/features/schedules/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/job"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func TestSchedulePolicyAndDeduplication(t *testing.T) {
	s, ctx := sqltest.Database(t)
	session, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "test"})
	sqltest.Require(t, err)
	now := time.Now().UTC().Truncate(time.Millisecond)
	sqltest.Require(t, s.SetSettings(ctx, session.ID, workdata.Settings{Followups: false}))
	_, err = s.CreateTask(ctx, schedulesdata.Task{SessionID: session.ID, Text: "reminder", Due: now.Add(-time.Minute), Interval: 30})
	sqltest.Require(t, err)
	expired := now.Add(-time.Minute)
	sqltest.Require(t, s.Signal(ctx, workdata.Signal{ID: "expired", SessionID: session.ID, Text: "expired", ExpiresAt: &expired}))
	event := workdata.Signal{ID: "valid", SessionID: session.ID, Text: "upstream changed"}
	sqltest.Require(t, s.Signal(ctx, event))
	sqltest.Require(t, s.Signal(ctx, event))
	sqltest.Require(t, s.Tick(ctx, now.Add(time.Second)))
	sqltest.Require(t, s.Tick(ctx, now.Add(35*time.Second)))
	msgs, err := s.Messages(ctx, session.ID, 20)
	sqltest.Require(t, err)
	if len(msgs) != 2 || msgs[0].Text != "reminder" || msgs[1].Text != "reminder" {
		t.Fatalf("only explicitly scheduled reminders should deliver: %+v", msgs)
	}
	sqltest.Require(t, s.SetSettings(ctx, session.ID, workdata.Settings{Followups: true}))
	sqltest.Require(t, s.Tick(ctx, now.Add(36*time.Second)))
	sqltest.Require(t, s.Tick(ctx, now.Add(37*time.Second)))
	msgs, err = s.Messages(ctx, session.ID, 20)
	sqltest.Require(t, err)
	if len(msgs) != 3 {
		t.Fatalf("delivered messages = %+v", msgs)
	}
	for _, item := range msgs {
		if item.Text != "reminder" && item.Text != event.Text {
			t.Fatalf("unexpected delivery = %+v", item)
		}
	}
	tasks, err := s.Tasks(ctx, session.ID)
	sqltest.Require(t, err)
	sqltest.Require(t, s.CancelTask(ctx, session.ID, tasks[0].ID))
	sqltest.Require(t, s.Tick(ctx, now.Add(2*time.Hour)))
	msgs, err = s.Messages(ctx, session.ID, 20)
	sqltest.Require(t, err)
	if len(msgs) != 3 {
		t.Fatalf("cancelled task delivered: %+v", msgs)
	}
}

func TestWaitingReminderCanBeCancelledBeforeDelivery(t *testing.T) {
	s, ctx := sqltest.Database(t)
	session, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "pending reminders"})
	sqltest.Require(t, err)
	now := time.Date(2026, 12, 4, 2, 0, 0, 0, time.UTC)
	sqltest.Require(t, s.SetSettings(ctx, session.ID, workdata.Settings{Followups: false, QuietFrom: "01:00", QuietTo: "03:00", TimeZone: "UTC"}))
	task, err := s.CreateTask(ctx, schedulesdata.Task{SessionID: session.ID, Text: "Cancel this delivery", Due: now})
	sqltest.Require(t, err)
	sqltest.Require(t, s.Tick(ctx, now))
	tasks, err := s.Tasks(ctx, session.ID)
	sqltest.Require(t, err)
	if len(tasks) != 1 || tasks[0].State != "pending_delivery" {
		t.Fatalf("waiting tasks = %+v", tasks)
	}
	sqltest.Require(t, s.CancelTask(ctx, session.ID, task.ID))
	sqltest.Require(t, s.SetSettings(ctx, session.ID, workdata.Settings{Followups: true}))
	sqltest.Require(t, s.Tick(ctx, now.Add(time.Hour)))
	messages, err := s.Messages(ctx, session.ID, 20)
	sqltest.Require(t, err)
	if len(messages) != 0 {
		t.Fatalf("cancelled deliveries = %+v", messages)
	}
}

func TestInvalidDeliveryDoesNotBlockOtherReminders(t *testing.T) {
	s, ctx := sqltest.Database(t)
	session, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "invalid delivery"})
	sqltest.Require(t, err)
	if err := s.Signal(ctx, workdata.Signal{ID: recorderr.NewID(), SessionID: session.ID, Text: "nul\x00event"}); !errors.Is(err, recorderr.ErrInvalid) {
		t.Fatalf("invalid event accepted: %v", err)
	}
	now := time.Now().UTC()
	yearZero := time.Date(0, 1, 1, 0, 0, 0, 0, time.UTC)
	if err := s.Signal(ctx, workdata.Signal{ID: recorderr.NewID(), SessionID: session.ID, Text: "bad expiry", ExpiresAt: &yearZero}); !errors.Is(err, recorderr.ErrInvalid) {
		t.Fatalf("invalid expiry accepted: %v", err)
	}
	offsetExpiry := now.In(time.FixedZone("offset", 20*3600)).Add(time.Hour)
	sqltest.Require(t, s.Signal(ctx, workdata.Signal{ID: recorderr.NewID(), SessionID: session.ID, Text: "valid normalized signal", ExpiresAt: &offsetExpiry}))

	nul, err := json.Marshal(deliverydata.Delivery{SessionID: session.ID, Text: "previously stored\x00result"})
	sqltest.Require(t, err)
	legacy := []string{
		string(nul), `{"sessionId":123,"text":"wrong ID type"}`, strings.Repeat("[", 500) + strings.Repeat("]", 500),
	}
	mixedCase := `{"sessionId":"` + session.ID + `","SESSIONID":"unknown","text":"exact field names"}`
	_, err = s.Pool.ExecContext(ctx, `INSERT INTO deliveries
		(delivery_id,job_id,source_run_id,payload_json,status,next_attempt_at,created_at,updated_at)
		VALUES(?1,'',?1,?2,'pending',?3,?3,?3)`, recorderr.NewID(), mixedCase, common.TimeBind(now))
	sqltest.Require(t, err)
	for _, stamp := range []string{"bad", "0000-01-01T00:00:00Z", "2030-01-01T00:00:00+20:00", "infinity"} {
		raw, err := json.Marshal(map[string]string{"sessionId": session.ID, "text": "bad expiry", "expiresAt": stamp})
		sqltest.Require(t, err)
		legacy = append(legacy, string(raw))
	}
	var keys []string
	for _, payload := range legacy {
		key := recorderr.NewID()
		keys = append(keys, key)
		_, err = s.Pool.ExecContext(ctx, `INSERT INTO deliveries
			(delivery_id,job_id,source_run_id,payload_json,status,next_attempt_at,created_at,updated_at)
			VALUES(?1,'',?1,?2,'pending',?3,?3,?3)`, key, payload, common.TimeBind(now))
		sqltest.Require(t, err)
	}
	_, err = s.CreateTask(ctx, schedulesdata.Task{SessionID: session.ID, Text: "Valid reminder", Due: now})
	sqltest.Require(t, err)
	sqltest.Require(t, s.Tick(ctx, now))
	var failed int
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, "SELECT count(*) FROM deliveries WHERE delivery_id IN (SELECT value FROM json_each(?1)) AND status='failed'", common.JsonArray(keys)).Scan(&failed))
	items, err := s.Messages(ctx, session.ID, 4)
	sqltest.Require(t, err)
	if failed != len(keys) || len(items) != 3 {
		t.Fatalf("%d malformed records failed (expected %d), messages=%+v", failed, len(keys), items)
	}
}

func TestBrokenDeliveryPreferencesRetainTheMessage(t *testing.T) {
	s, ctx := sqltest.Database(t)
	session, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "invalid preferences"})
	sqltest.Require(t, err)
	_, err = s.Pool.ExecContext(ctx, `UPDATE session_settings SET settings_json='{"followups":"no"}' WHERE session_id=?1`, session.ID)
	sqltest.Require(t, err)
	now := time.Now().UTC()
	item, err := s.CreateTask(ctx, schedulesdata.Task{SessionID: session.ID, Text: "Keep this message", Due: now})
	sqltest.Require(t, err)
	sqltest.Require(t, s.Tick(ctx, now))
	tasks, err := s.Tasks(ctx, session.ID)
	sqltest.Require(t, err)
	if len(tasks) != 1 || tasks[0].ID != item.ID || tasks[0].State != "pending_delivery" {
		t.Fatalf("invalid preferences lost the delivery: %+v", tasks)
	}
	sqltest.Require(t, s.SetSettings(ctx, session.ID, workdata.Settings{Followups: true}))
	sqltest.Require(t, s.Tick(ctx, now.Add(time.Minute)))
	messages, err := s.Messages(ctx, session.ID, 5)
	sqltest.Require(t, err)
	if len(messages) != 1 || messages[0].Text != item.Text {
		t.Fatalf("could not recover the message: %+v", messages)
	}
}

func TestPausedDeliveryPageDoesNotBlockOtherSessions(t *testing.T) {
	s, ctx := sqltest.Database(t)
	paused, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "paused"})
	sqltest.Require(t, err)
	active, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "active"})
	sqltest.Require(t, err)
	sqltest.Require(t, s.SetSettings(ctx, paused.ID, workdata.Settings{Followups: false}))
	now := time.Now().UTC()
	_, err = s.Pool.ExecContext(ctx, `WITH RECURSIVE series(number) AS (SELECT 1 UNION ALL SELECT number+1 FROM series WHERE number<205) INSERT INTO deliveries
		(delivery_id,job_id,source_run_id,payload_json,status,next_attempt_at,created_at,updated_at)
		SELECT ?1||number,'','',json_object('sessionId',?1,'text','paused'),
			'pending',?2,?2,?2 FROM series`, paused.ID, common.TimeBind(now.Add(-time.Second)))
	sqltest.Require(t, err)
	_, err = s.CreateTask(ctx, schedulesdata.Task{SessionID: active.ID, Text: "Still deliver", Due: now})
	sqltest.Require(t, err)
	sqltest.Require(t, s.Tick(ctx, now))
	messages, err := s.Messages(ctx, active.ID, 5)
	sqltest.Require(t, err)
	if len(messages) != 1 || messages[0].Text != "Still deliver" {
		t.Fatalf("older paused messages blocked delivery: %+v", messages)
	}
}

func TestCalendarAcrossDST(t *testing.T) {
	task := schedulesdata.Task{Cron: "0 9 * * 1-5", TimeZone: "America/New_York"}
	friday := time.Date(2026, 3, 6, 14, 0, 0, 0, time.UTC)
	actual, err := job.NextCron(task.Cron, task.TimeZone, friday)
	sqltest.Require(t, err)
	want := time.Date(2026, 3, 9, 13, 0, 0, 0, time.UTC)
	if !actual.Equal(want) {
		t.Fatalf("got %s, want %s", actual, want)
	}
}
