package settings_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	"github.com/dearsprout/sprout/internal/features/modelsettings"
	data "github.com/dearsprout/sprout/internal/features/modelsettings/contract"
	work "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/job"
	"github.com/dearsprout/sprout/internal/shared/quota"
)

func TestPauseAdmission(t *testing.T) {
	s, ctx := sqltest.Database(t)
	primary, err := s.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	sqltest.Require(t, s.Migrate(ctx))
	c := modelsettings.Configure(modelsettings.Snapshot{Roles: []modelsettings.RoleStatus{{ID: data.Main, ProviderID: "a"}, {ID: data.Video, ProviderID: "v"}}}, map[string]modelsettings.Connection{"a": {APIKey: "one"}, "v": {APIKey: "one"}}, "")
	open := func() *modelsettings.Availability {
		g, err := modelsettings.OpenAvailability(ctx, s, c, 1)
		sqltest.Require(t, err)
		s.WorkStore.ModelAvailable = g.Available
		return g
	}
	g := open()
	g.Bind("a").Report(quota.ErrExhausted)
	g = open()
	g.Bind("v").Report(quota.ErrExhausted)
	messages, err := s.Messages(ctx, primary.ID, 20)
	sqltest.Require(t, err)
	if len(messages) != 1 || !strings.Contains(messages[0].Text, "聊天、视频生成") {
		t.Fatalf("notice count=%d", len(messages))
	}
	submit := func(kind, model string) work.Work {
		w, err := s.Submit(ctx, work.Submission{SessionID: primary.ID, Kind: kind, Text: "test", Model: model})
		sqltest.Require(t, err)
		return w
	}
	bg := submit("research", "a/test")
	_, err = s.Pool.ExecContext(ctx, "INSERT INTO research_signals(work_id,expires_at) VALUES(?,utc_now())", bg.ID)
	sqltest.Require(t, err)
	chat := submit("chat", "a/test")
	claim := func(id string) work.Work {
		w, err := s.Claim(ctx, "test", time.Minute)
		sqltest.Require(t, err)
		if w.ID != id || w.Failures != 0 {
			t.Fatal(w.Kind, w.Failures)
		}
		return w
	}
	w := claim(chat.ID)
	sqltest.Require(t, s.Finish(ctx, w, "done", ""))
	if _, err = s.Claim(ctx, "test", time.Minute); !errors.Is(err, job.ErrNoWork) {
		t.Fatal(err)
	}
	g.Bind("v").Report(nil)
	w = claim(bg.ID)
	if w.Generation != 1 || !w.Background {
		t.Fatal(w.Generation)
	}
	g.Bind("a").Report(quota.ErrExhausted)
	sqltest.Require(t, s.PauseWork(ctx, w, "a"))
	if _, err = s.Claim(ctx, "test", time.Minute); !errors.Is(err, job.ErrNoWork) {
		t.Fatal(err)
	}
	g.Bind("a").Report(nil)
	w = claim(bg.ID)
	if w.Generation != 2 {
		t.Fatal(w.Generation)
	}
}
