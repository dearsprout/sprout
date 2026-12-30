package settings_test

import (
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	data "github.com/dearsprout/sprout/internal/features/modelsettings/contract"
)

func TestModelUsageAggregation(t *testing.T) {
	s, ctx := sqltest.Database(t)
	session := sqltest.TaskMovePrimary(t, s)
	sqltest.Require(t, s.Migrate(ctx))
	var version, sessions, fks, count int
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT (SELECT user_version FROM pragma_user_version),
 (SELECT count(*) FROM sessions WHERE session_id=?),(SELECT count(*) FROM pragma_foreign_key_check),
 (SELECT count(*) FROM model_usage_hours)`, session.ID).Scan(&version, &sessions, &fks, &count))
	if version != common.SchemaVersion || sessions != 1 || fks != 0 || count != 0 {
		t.Fatal(version, sessions, fks, count)
	}
	now := time.Now().UTC().Truncate(time.Hour)
	h := data.Hour{Provider: "a", Model: "name", Start: now, Counts: data.Counts{Calls: 1, InputTokens: 4, CachedInputTokens: 3, OutputTokens: 2, ReasoningTokens: 1}}
	sqltest.Require(t, s.AddModelUsage(ctx, h))
	h.Failed = 1
	sqltest.Require(t, s.AddModelUsage(ctx, h))
	h.Start = now.AddDate(0, -2, 0)
	sqltest.Require(t, s.AddModelUsage(ctx, h))
	h.Provider = "deleted"
	h.Start = now.AddDate(0, -3, 0)
	sqltest.Require(t, s.AddModelUsage(ctx, h))
	sqltest.Require(t, s.Migrate(ctx))
	rows, since, err := s.ModelUsage(ctx, []string{"a"}, now)
	sqltest.Require(t, err)
	if len(rows) != 1 || since == nil || !since.Equal(now.AddDate(0, -2, 0)) || !rows[0].Start.Equal(now) || rows[0].Counts != (data.Counts{Calls: 2, Failed: 1, InputTokens: 8, CachedInputTokens: 6, OutputTokens: 4, ReasoningTokens: 2}) {
		t.Fatal(rows, since)
	}
	rows, since, err = s.ModelUsage(ctx, []string{"new"}, now)
	if err != nil || len(rows) != 0 || since != nil {
		t.Fatal(rows, since, err)
	}
}

func TestUsageCategoriesPreserveHourlyTotals(t *testing.T) {
	s, ctx := sqltest.Database(t)
	sqltest.Require(t, s.AddModelUsage(ctx, data.Hour{Provider: "a", Model: "model", Category: "unclassified", Start: time.Unix(3600, 0), Counts: data.Counts{Calls: 7, Failed: 2, InputTokens: 100, CachedInputTokens: 45, OutputTokens: 30, ReasoningTokens: 5}}))
	sqltest.Require(t, s.AddModelUsage(ctx, data.Hour{Provider: "removed", Model: "other", Category: "unclassified", Start: time.Unix(7200, 0), Counts: data.Counts{Calls: 1, Failed: 1}}))
	var n int
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT count(*) FROM model_usage_hours WHERE category='unclassified'`).Scan(&n))
	if n != 2 {
		t.Fatal(n)
	}
	check := func(want data.Counts) {
		t.Helper()
		rows, since, err := s.ModelUsage(ctx, []string{"a"}, time.Unix(0, 0))
		sqltest.Require(t, err)
		if len(rows) != 1 || since == nil || since.Unix() != 3600 || rows[0].Counts != want {
			t.Fatal(rows, since)
		}
	}
	check(data.Counts{Calls: 7, Failed: 2, InputTokens: 100, CachedInputTokens: 45, OutputTokens: 30, ReasoningTokens: 5})
	for _, category := range []string{"chat", "proactivity.prepare", "chat"} {
		sqltest.Require(t, s.AddModelUsage(ctx, data.Hour{Provider: "a", Model: "model", Category: category, Start: time.Unix(3600, 0), Counts: data.Counts{Calls: 1, InputTokens: 8, CachedInputTokens: 2, OutputTokens: 4, ReasoningTokens: 1}}))
	}
	check(data.Counts{Calls: 10, Failed: 2, InputTokens: 124, CachedInputTokens: 51, OutputTokens: 42, ReasoningTokens: 8})
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT call_count FROM model_usage_hours WHERE category='chat'`).Scan(&n))
	if n != 2 {
		t.Fatal(n)
	}
}
