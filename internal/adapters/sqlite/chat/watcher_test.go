package chat_test

import (
	"encoding/json"
	"testing"

	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	data "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	proactive "github.com/dearsprout/sprout/internal/features/proactivity/tools"
	roles "github.com/dearsprout/sprout/internal/features/roles/contract"
	work "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/tool"
)

func TestWatcherLiteralPreviewAndDelivery(t *testing.T) {
	s, ctx := sqltest.Database(t)
	primary, err := s.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	r := proactive.Tools{Registration: &roles.Registration{Entries: tool.New[roles.Entry]()}, Watchers: s}
	r.RegisterWatchers()
	invoke := func(name string, args map[string]string) any {
		t.Helper()
		raw, err := json.Marshal(args)
		sqltest.Require(t, err)
		var a tool.Arguments
		sqltest.Require(t, json.Unmarshal(raw, &a))
		v, err := r.Entries.Get("watcher."+name).Handle(ctx, roles.Invocation{Work: work.Work{Submission: work.Submission{ID: "w", SessionID: primary.ID}}}, a)
		sqltest.Require(t, err)
		return v
	}
	watcher := invoke("create", map[string]string{"match": "a.b", "notification": "hit"}).(data.Watcher)
	id := map[string]string{"id": watcher.ID}
	if invoke("get", id) != watcher || len(invoke("list", nil).([]data.Watcher)) != 1 {
		t.Fatal("missing watcher")
	}
	for text, want := range map[string]int{"axb": 0, "prefix a.b": 1} {
		if got := invoke("dry_run", map[string]string{"body": text}).([]data.Watcher); len(got) != want {
			t.Fatal(text, got)
		}
	}
	invoke("update", map[string]string{"id": watcher.ID, "match": "a.b", "notification": "updated"})
	for _, text := range []string{"axb", "prefix a.b", "prefix a.b"} {
		sqltest.Require(t, s.Signal(ctx, work.Signal{ID: text, SessionID: primary.ID, Text: text}))
	}
	var total, hits int
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT count(*),sum(json_extract(payload_json,'$.text')='updated') FROM deliveries`).Scan(&total, &hits))
	if total != 3 || hits != 1 {
		t.Fatalf("deliveries=%d notifications=%d", total, hits)
	}
	invoke("delete", id)
	if len(invoke("list", nil).([]data.Watcher)) != 0 {
		t.Fatal("watcher not removed")
	}
}
