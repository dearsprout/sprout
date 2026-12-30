package settings_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	sqlite "github.com/dearsprout/sprout/internal/adapters/sqlite"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/bootstrap/policies"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	feeddata "github.com/dearsprout/sprout/internal/features/feed/contract"
	usercontextdata "github.com/dearsprout/sprout/internal/features/usercontext/contract"
	server "github.com/dearsprout/sprout/internal/transport/http"
)

func TestUserTimeZoneHTTPAndFeedProjection(t *testing.T) {
	s, ctx := sqltest.Database(t)
	app := server.New(s, server.Config{})
	call := func(method, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "http://localhost/api/v1/user/time-zone", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		app.ServeHTTP(w, r)
		return w
	}
	read := call("GET", "")
	var initial usercontextdata.TimeZone
	sqltest.Require(t, json.Unmarshal(read.Body.Bytes(), &initial))
	if read.Code != 200 || initial.TimeZone != "UTC" || initial.Source != "default" || initial.Revision != 0 {
		t.Fatal(read.Body.String())
	}
	// Context can be initialized before onboarding without creating a session.
	var sessions int
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT count(*) FROM sessions`).Scan(&sessions))
	if sessions != 0 {
		t.Fatal("timezone GET created a session")
	}
	_, err := s.Pool.ExecContext(ctx, `INSERT INTO feed_schedule_slots(slot_id,lane,policy,schedule_revision,opens_at,closes_at,status,reason) VALUES('waiting-old-zone','edition','system',0,?1,?2,'waiting','model_unavailable')`, common.TimeBind(time.Now()), common.TimeBind(time.Now().Add(time.Hour)))
	sqltest.Require(t, err)
	for _, body := range []string{`{}`, `{"timeZone":"UTC"}`, `{"timeZone":"Local","revision":0}`, `{"timeZone":"+08:00","revision":0}`, `{"timeZone":"Bad/Zone","revision":0}`, `{"timeZone":"","revision":0}`, `{"timeZone":"UTC","revision":-1}`} {
		if r := call("PUT", body); r.Code != 400 {
			t.Fatalf("invalid %s: %d %s", body, r.Code, r.Body.String())
		}
	}
	r := call("PUT", `{"timeZone":"Asia/Shanghai","revision":0,"unknown":1}`)
	var value usercontextdata.TimeZone
	sqltest.Require(t, json.Unmarshal(r.Body.Bytes(), &value))
	if r.Code != 200 || value.TimeZone != "Asia/Shanghai" || value.Source != "device" || value.Revision != 1 {
		t.Fatal(r.Code, r.Body.String())
	}
	schedule, err := s.FeedSchedule(ctx)
	sqltest.Require(t, err)
	if schedule.TimeZone != value.TimeZone || !schedule.Enabled || schedule.Policy != feeddata.ScheduleSystem {
		t.Fatal(schedule)
	}
	var reason string
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT reason FROM feed_schedule_slots WHERE slot_id='waiting-old-zone' AND status='expired'`).Scan(&reason))
	if reason != "time_zone_changed" {
		t.Fatal(reason)
	}
	for i := 0; i < 2; i++ {
		r = call("PUT", `{"timeZone":"Asia/Shanghai","revision":1}`)
		if r.Code != 200 {
			t.Fatal(r.Body.String())
		}
	}
	again, err := s.FeedSchedule(ctx)
	sqltest.Require(t, err)
	if again != schedule {
		t.Fatal("same-zone report moved feed schedule")
	}
	r = call("PUT", `{"timeZone":"America/New_York","revision":0}`)
	if r.Code != 409 || !strings.Contains(r.Body.String(), `"current"`) || !strings.Contains(r.Body.String(), `"Asia/Shanghai"`) {
		t.Fatal(r.Code, r.Body.String())
	}
	var events int
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT count(*) FROM feed_events WHERE kind='schedule_changed'`).Scan(&events))
	if events != 1 {
		t.Fatalf("timezone emitted %d schedule events", events)
	}
	// Reopening the actual SQLite file must retain the user value at startup.
	reopened, err := sqlite.Open(ctx, os.Getenv("SPROUT_TEST_DATABASE_PATH"), policies.New())
	sqltest.Require(t, err)
	defer reopened.Close()
	sqltest.Require(t, reopened.Migrate(ctx))
	sqltest.Require(t, reopened.ConfigureFeedSystem(ctx, feeddata.SystemConfiguration{}))
	stored, err := reopened.UserTimeZone(ctx)
	sqltest.Require(t, err)
	if stored != value {
		t.Fatalf("restart lost user context: %+v", stored)
	}
	runs, err := s.FeedRuns(ctx)
	sqltest.Require(t, err)
	if len(runs) != 0 {
		t.Fatal("timezone report started model work")
	}
}

func TestUserTimeZoneConcurrentWritersAndUTCConfirmation(t *testing.T) {
	s, ctx := sqltest.Database(t)
	confirmed, err := s.SetUserTimeZone(ctx, "UTC", 0)
	sqltest.Require(t, err)
	if confirmed.Revision != 1 || confirmed.Source != "device" {
		t.Fatal(confirmed)
	}
	app := server.New(s, server.Config{})
	results := make(chan int, 2)
	for _, zone := range []string{"Europe/Paris", "America/New_York"} {
		go func(zone string) {
			r := httptest.NewRequest(http.MethodPut, "http://localhost/api/v1/user/time-zone", strings.NewReader(`{"timeZone":"`+zone+`","revision":1}`))
			r.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			app.ServeHTTP(w, r)
			results <- w.Code
		}(zone)
	}
	a, b := <-results, <-results
	if !(a == 200 && b == 409 || a == 409 && b == 200) {
		t.Fatal(a, b)
	}
	current, err := s.UserTimeZone(ctx)
	sqltest.Require(t, err)
	if current.Revision != 2 {
		t.Fatal(current)
	}
	other, otherCtx := sqltest.Database(t)
	isolated, err := other.UserTimeZone(otherCtx)
	sqltest.Require(t, err)
	if isolated.Revision != 0 || isolated.TimeZone != "UTC" {
		t.Fatal("cross-instance timezone leak", isolated)
	}
}

func TestUserTimeZonePreservesIANAOffsetRules(t *testing.T) {
	s, ctx := sqltest.Database(t)
	_, err := s.SetUserTimeZone(ctx, "America/New_York", 0)
	sqltest.Require(t, err)
	schedule, err := s.FeedSchedule(ctx)
	sqltest.Require(t, err)
	location, err := time.LoadLocation(schedule.TimeZone)
	sqltest.Require(t, err)
	_, winter := time.Date(2026, 1, 15, 9, 0, 0, 0, location).Zone()
	_, summer := time.Date(2026, 7, 15, 9, 0, 0, 0, location).Zone()
	if winter != -5*3600 || summer != -4*3600 {
		t.Fatal(winter, summer)
	}
}

func TestUserTimeZoneRollsBackWhenFeedProjectionFails(t *testing.T) {
	s, ctx := sqltest.Database(t)
	_, err := s.Pool.ExecContext(ctx, `CREATE TRIGGER reject_timezone_update BEFORE UPDATE ON feed_schedule BEGIN SELECT RAISE(ABORT,'fixture failure'); END`)
	sqltest.Require(t, err)
	if _, err := s.SetUserTimeZone(ctx, "Asia/Shanghai", 0); err == nil {
		t.Fatal("Feed projection failure was ignored")
	}
	value, err := s.UserTimeZone(ctx)
	sqltest.Require(t, err)
	if value.TimeZone != "UTC" || value.Revision != 0 {
		t.Fatalf("partially committed user context: %+v", value)
	}
}
