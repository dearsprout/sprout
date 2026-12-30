package apps_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"reflect"

	"testing"

	appsstore "github.com/dearsprout/sprout/internal/adapters/sqlite/apps"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	dynamicdata "github.com/dearsprout/sprout/internal/features/apps/dynamic/contract"
	icons "github.com/dearsprout/sprout/internal/features/icons"
)

// Even templates without per-record versions must reject writes from an
// outdated page. Exercise the publication check around the actual programs.
func TestDynamicTemplatePublicationConflicts(t *testing.T) {
	store, ctx := sqltest.Database(t)
	for _, tc := range []struct{ name, action, args string }{
		{"habit", "add_habit", `{"name":"读诗"}`},
		{"ledger", "add_entry", `{"kind":"in","cents":10,"day":"2026-03-01"}`},
		{"metric", "record_value", `{"value":3,"day":"2026-03-01"}`},
		{"collection", "add_item", `{"title":"春","stage":"want","rating":0}`},
		{"board", "add_task", `{"title":"春","stage":"todo"}`},
		{"scoreboard", "add_round", `{"scores":[9,-3,-3,-3]}`},
		{"flashcards", "add_card", `{"front":"一","back":"one","day":"2026-03-01"}`},
		{"assistant", "add_note", `{"text":"出发"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			read := func(file string) []byte {
				t.Helper()
				b, err := os.ReadFile("../../../../extensions/skills/sprout-app-building/templates/" + tc.name + "/" + file)
				sqltest.Require(t, err)
				return b
			}
			src := dynamicdata.Source{Title: tc.name, HTML: string(read("index.html")), Program: string(read("server.js")), InitialState: read("state.json")}
			if tc.name == "assistant" {
				src.Capabilities = []dynamicdata.Capability{{Uses: []string{"task"}, Action: "request_digest", ExpectsAction: "save_digest"}}
			}
			pub := sqltest.PublishDynamicTaskFixture(t, ctx, store, src)
			want, err := icons.ExpandIllustrations(src.HTML, dynamicdata.MaxPage)
			sqltest.Require(t, err)
			got, err := store.DynamicResource(ctx, pub.AppID, pub.Version)
			sqltest.Require(t, err)
			if got != want {
				t.Fatal("direct publication differs from expanded template")
			}
			write := func(id, action, args string) dynamicdata.Reply {
				t.Helper()
				reply, created, err := store.ActOnDynamicApp(ctx, pub.AppID, pub.Version, dynamicdata.Call{ID: id, Name: action, Args: json.RawMessage(args)})
				sqltest.Require(t, err)
				if !created || bytes.Contains(reply.Data, []byte(`"error"`)) {
					t.Fatalf("%s: %s, created=%t", action, reply.Data, created)
				}
				return reply
			}
			write("first", tc.action, tc.args)
			if tc.name == "assistant" {
				if !reflect.DeepEqual(pub.Capabilities, src.Capabilities) {
					t.Fatal(pub.Capabilities)
				}
				notes := write("second", "add_note", `{"text":"到达"}`)
				request := write("request", "request_digest", "{}")
				if request.Task == nil || request.Revision != notes.Revision {
					t.Fatalf("digest admission: %+v", request)
				}
				status, err := store.DynamicAppTaskStatus(ctx, pub.AppID, pub.Version, request.Task.TaskID)
				sqltest.Require(t, err)
				if status.ExpectedAction != "save_digest" || status.Status != "queued" {
					t.Fatal(status)
				}
			}
			src.Title += "新版"
			current, err := sqltest.SeedDynamicPage(ctx, store, pub.AppID, src)
			sqltest.Require(t, err)
			before, err := appsstore.DynamicSnapshot(ctx, store.Pool, pub.AppID)
			sqltest.Require(t, err)
			_, created, err := store.ActOnDynamicApp(ctx, pub.AppID, pub.Version, dynamicdata.Call{ID: "stale", Name: tc.action, Args: json.RawMessage(tc.args)})
			if !errors.Is(err, dynamicdata.ErrPublicationChanged) || created {
				t.Fatalf("stale write: created=%t, error=%v", created, err)
			}
			after, err := appsstore.DynamicSnapshot(ctx, store.Pool, pub.AppID)
			sqltest.Require(t, err)
			if after.Version != current.Version || after.Revision != before.Revision || !bytes.Equal(after.State, before.State) {
				t.Fatal("stale write changed publication or state")
			}
		})
	}
}
