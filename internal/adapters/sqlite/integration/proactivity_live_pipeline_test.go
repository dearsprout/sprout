package integration_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	inference "github.com/dearsprout/sprout/internal/adapters/model"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
)

// Explicit provider opt-in. Only synthetic memory in a disposable database.
func TestR11LiveMemoryPipeline(t *testing.T) {
	model := os.Getenv("SPROUT_PROACTIVE_LIVE_MODEL")
	if model == "" {
		t.Skip("explicit synthetic provider integration only")
	}
	s, ctx := sqltest.Database(t)
	setObservationMorning(t, s)
	primary, err := s.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	sqltest.Require(t, s.SetSettings(ctx, primary.ID, workdata.Settings{Followups: true, TimeZone: "UTC"}))
	memory := "\u6211\u559c\u6b22\u5199\u77ed\u7bc7\u5c0f\u8bf4\uff0c\u5f00\u5934\u5bb9\u6613\u5361\u4f4f\uff0c\u5e0c\u671b\u6709\u53ef\u53cd\u590d\u4f7f\u7528\u7684\u5199\u4f5c\u7ec3\u4e60\u3002\u4e0d\u8981\u50ac\u4fc3\u6216\u63d0\u9192\u3002"
	s.SetBackgroundContextSource(func() (proactivitydata.UserContext, error) { return proactivitydata.UserContext{Memory: memory}, nil })
	sqltest.Require(t, s.TickProactivity(ctx, []string{model}))
	var workID string
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT work_id FROM proactivity_checks WHERE session_id=?1`, primary.ID).Scan(&workID))
	runtime := sqltest.NewRuntime(s, inference.Config{Endpoint: os.Getenv("SPROUT_PROACTIVE_LIVE_URL"), APIKey: os.Getenv("SPROUT_PROACTIVE_LIVE_KEY"), Model: model}, nil, nil, nil, nil)
	runctx, cancel := context.WithTimeout(ctx, 185*time.Second)
	done := make(chan error, 1)
	go func() { done <- runtime.Run(runctx) }()
	defer func() { cancel(); <-done }()
	started := time.Now()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	var status string
wait:
	for {
		sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT status FROM work_items WHERE work_id=?1`, workID).Scan(&status))
		if status == "completed" || status == "failed" {
			break
		}
		select {
		case <-runctx.Done():
			break wait
		case <-ticker.C:
		}
	}
	if status != "completed" {
		t.Fatalf("synthetic background pipeline status=%s after %s", status, time.Since(started))
	}
	var cards, apps, messages, deliveries int
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT count(*) FROM ideas WHERE owner_session_id=?1`, primary.ID).Scan(&cards))
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT count(*) FROM session_settings WHERE kind='app'`).Scan(&apps))
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT count(*) FROM messages`).Scan(&messages))
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT count(*) FROM deliveries`).Scan(&deliveries))
	if cards == 0 || apps != 0 || messages != 0 || deliveries != 0 {
		t.Fatalf("cards=%d apps=%d messages=%d deliveries=%d", cards, apps, messages, deliveries)
	}
	var checkpoint json.RawMessage
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT payload_json FROM work_records WHERE work_id=?1 AND domain IN ('observation','conversation')`, workID).Scan(common.JsonInto(&checkpoint)))
	proof, _ := json.MarshalIndent(map[string]any{"model": model, "status": status, "cards": cards, "apps": apps, "messages": messages, "deliveries": deliveries, "elapsedSeconds": time.Since(started).Seconds(), "checkpoint": checkpoint, "syntheticOnly": true, "privateDatabaseCleanedByTest": true}, "", "  ")
	if dir := os.Getenv("SPROUT_PROACTIVE_LIVE_OUTPUT"); dir != "" {
		sqltest.Require(t, os.WriteFile(filepath.Join(dir, "memory-database-pipeline.json"), proof, 0600))
	}
	t.Logf("real prepare/selector/database: cards=%d no chat or automatic apps, %.2fs", cards, time.Since(started).Seconds())
}
