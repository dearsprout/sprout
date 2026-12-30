package feed_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	inference "github.com/dearsprout/sprout/internal/adapters/model"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	feedstore "github.com/dearsprout/sprout/internal/adapters/sqlite/feed"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	"github.com/dearsprout/sprout/internal/capabilities/web"
	feeddata "github.com/dearsprout/sprout/internal/features/feed/contract"
	"github.com/dearsprout/sprout/internal/shared/publicweb"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

// Replay the failed Edition's malformed media, wrong path, conflicting
// revision and edits in submission-only turns, through the real SQLite desk.
func TestEditionPublishesLastValidDocumentsOnExhaustion(t *testing.T) {
	store, ctx := sqltest.Database(t)
	primary := sqltest.TaskMovePrimary(t, store)
	var run feeddata.Run
	sqltest.Require(t, store.Write(ctx, func(tx *common.Tx) error {
		var err error
		run, err = feedstore.SubmitFeedRun(ctx, tx, feeddata.RunRequest{ID: recorderr.NewID(), SessionID: primary.ID, Instruction: feeddata.ScheduledBrief, Model: "fixture"}, feedstore.FeedAdmission{Trigger: feeddata.TriggerRegenerate})
		return err
	}))
	work := sqltest.LeaseFeed(t, store, run)
	var attempts atomic.Int32
	fixture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []struct{ Role, Content string }
		}
		if err := sqltest.DecodeModelFixture(r.Body, &req); err != nil {
			t.Error(err)
			http.Error(w, "fixture", 400)
			return
		}
		var p packet
		for _, msg := range req.Messages {
			var next packet
			if msg.Role == "user" && json.Unmarshal([]byte(msg.Content), &next) == nil && next.Stage != "" {
				p = next
			}
		}
		n := attempts.Add(1)
		send := func(name string, args any) { sendTool(w, fmt.Sprint(n), name, args) }
		submit := func(v obj) { send("feed.finish_step", obj{"output": v}) }
		write := func(path string, v any) {
			raw, _ := json.Marshal(v)
			send("feed.write_file", obj{"path": path, "content": string(raw)})
		}
		switch n {
		case 1:
			submit(obj{"assignments": []obj{{"beat": "web", "topic": "pond", "angle": "候鸟观测"}}})
		case 2:
			send("browser.search", obj{"primary_query": obj{"query": "pond", "language_code": "zh"}, "time_sensitivity": "recent_90d"})
		case 3, 4:
			f := obj{"synthesis": "湿地有候鸟", "sources": storySources("pond", false)}
			if n == 3 {
				f["media"] = []obj{{"url": fabricated}}
			}
			submit(obj{"findings": []obj{f}})
		case 5:
			write(p.Draft, obj{"posts": []obj{{"title": "湿地", "category": "生态", "body_md": "最初的稿件", "why_did_i_see_this": "关注湿地", "sources": storySources("pond", true), "time_sensitivity": "recent_90d"}}})
		case 6:
			write(p.Draft, obj{"posts": []obj{}})
		case 7, 9, 14, 15:
			send("feed.finish_step", obj{"path": "/wrong.json"})
		case 8:
			send("feed.update_draft", obj{"revision": 99, "changes": obj{"media": []string{fabricated}}})
		case 10, 11:
			if p.Stage != "sources" || !strings.Contains(string(p.Audit), fabricated) {
				t.Errorf("missing audit on turn %d", n)
			}
			body := "已修改 [原文](" + storyURL("pond") + ") [可见文字](" + fabricated + ")"
			if n == 11 {
				body = "不应执行重复修改"
			}
			send("feed.update_draft", obj{"post_index": 0, "changes": obj{"body_md": body}})
		case 12:
			if p.Stage != "taste" {
				t.Error("audit did not advance")
			}
			send("feed.update_draft", obj{"changes": obj{"body_md": "收尾轮不再改稿"}})
		case 13:
			write(p.Selection, obj{"selected": []int{0}, "flags": []obj{{"id": 0, "defect": "标题过短"}}})
		case 16:
			send("feed.update_draft", obj{"changes": obj{"0": obj{"title": "候鸟归来"}}})
		case 17:
			send("feed.update_draft", obj{"changes": obj{"0": obj{"title": "重复修改"}}})
		default:
			t.Errorf("unexpected inference %d (%s)", n, p.Stage)
			http.Error(w, "unexpected inference", 400)
		}
	}))
	defer fixture.Close()
	rt := sqltest.NewRuntime(store, inference.Config{Endpoint: fixture.URL, Model: "fixture"}, nil, nil, nil, nil)
	rt.SetSearcher(web.SearchFunc(func(_ context.Context, q web.Query) (web.Response, error) {
		return web.Response{Query: q.Query, Results: []web.Result{{URL: storyURL("pond"), Title: "湿地"}}}, nil
	}))
	rt.SetPublicReader(func(context.Context, string) (publicweb.Page, error) {
		t.Error("unexpected page read")
		return publicweb.Page{}, recorderr.ErrInvalid
	})
	sqltest.Require(t, rt.Editorial().Execute(ctx, work))
	settled, err := fixtureRun(store, ctx, work.ID)
	sqltest.Require(t, err)
	if len(settled.PostIDs) != 1 || settled.TerminalReason != "" || !slices.Contains(settled.Warnings, "unobserved_url_stripped") || attempts.Load() != 17 {
		t.Fatalf("posts=%v reason=%s warnings=%v attempts=%d", settled.PostIDs, settled.TerminalReason, settled.Warnings, attempts.Load())
	}
	post, err := store.FeedPost(ctx, settled.PostIDs[0])
	sqltest.Require(t, err)
	if post.Title != "候鸟归来" || post.Body != "已修改 [原文]("+storyURL("pond")+") 可见文字" || len(post.Sources) != 1 || post.SourceURL != storyURL("pond") {
		t.Fatalf("lost retained document: %+v", post)
	}
	for stage, want := range map[string]int{"writer-0/draft": 3, "writer-0/media": 2, "writer-0/sources": 2, "writer-0/taste": 1, "editor/select": 3, "editor/repair": 2} {
		var used int
		sqltest.Require(t, store.Pool.QueryRowContext(ctx, `SELECT json_extract(cursor_json,'$.Attempts') FROM run_cursors WHERE run_id=?`, work.ID+"/session/"+stage).Scan(&used))
		if used != want {
			t.Fatalf("%s used %d, want %d", stage, used, want)
		}
	}
	// A settled edition reads published posts and domain records. Its private
	// stage runs can lose their intermediate items without changing either.
	records := sqltest.SnapshotRows(t, store, ctx, "SELECT * FROM feed_records ORDER BY work_id,record_id")
	n, err := store.PruneRunItems(ctx, time.Now().Add(31*24*time.Hour))
	sqltest.Require(t, err)
	after, err := fixtureRun(store, ctx, work.ID)
	sqltest.Require(t, err)
	published, err := store.FeedPost(ctx, post.ID)
	sqltest.Require(t, err)
	if n == 0 || !reflect.DeepEqual(after, settled) || !reflect.DeepEqual(published, post) ||
		!reflect.DeepEqual(records, sqltest.SnapshotRows(t, store, ctx, "SELECT * FROM feed_records ORDER BY work_id,record_id")) {
		t.Fatal("retention changed edition or did not cover stage runs")
	}
}
