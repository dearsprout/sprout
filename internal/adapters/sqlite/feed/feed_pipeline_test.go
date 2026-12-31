package feed_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	inference "github.com/dearsprout/sprout/internal/adapters/model"
	"github.com/dearsprout/sprout/internal/adapters/sqlite"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	feedstore "github.com/dearsprout/sprout/internal/adapters/sqlite/feed"
	"github.com/dearsprout/sprout/internal/bootstrap/policies"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	"github.com/dearsprout/sprout/internal/capabilities/web"
	"github.com/dearsprout/sprout/internal/features/feed"
	feeddata "github.com/dearsprout/sprout/internal/features/feed/contract"
	promptdata "github.com/dearsprout/sprout/internal/features/prompts/contract"
	"github.com/dearsprout/sprout/internal/shared/publicweb"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func sendTool(w http.ResponseWriter, id, name string, args any) {
	raw, _ := json.Marshal(args)
	msg := map[string]any{"role": "assistant", "content": "", "tool_calls": []any{map[string]any{"id": id, "type": "function", "function": map[string]any{"name": name, "arguments": string(raw)}}}}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"finish_reason": "tool_calls", "message": msg}}})
}

type packet struct {
	Feed       feeddata.Plan          `json:"feed"`
	Taste      []feeddata.TasteNote   `json:"taste"`
	Stage      string                 `json:"stage"`
	Draft      string                 `json:"draft_file"`
	Report     string                 `json:"report_file"`
	Selection  string                 `json:"selection_file"`
	Assignment struct{ Topic string } `json:"assignment"`
	Audit      json.RawMessage        `json:"audit"`
	Style      string                 `json:"style"`
	Drafts     json.RawMessage        `json:"drafts"`
	Material   json.RawMessage        `json:"report"`
}
type obj = map[string]any

const fabricated = "https://fiction.example/invented"

func storyURL(topic string) string { return "https://archive.example/" + topic }
func storySources(topic string, bad bool) []obj {
	var date any = "2010-02-01"
	if topic == "pond" {
		date = nil
	}
	refs := []obj{{"url": storyURL(topic), "title": "观测 " + topic, "published_at": date}}
	if bad {
		refs = append(refs, obj{"url": fabricated, "title": "误引", "published_at": nil})
	}
	return refs
}

func admitHourlyPulse(t *testing.T, store *sqlite.Store) (feeddata.Run, time.Time) {
	t.Helper()
	ctx := t.Context()
	// Exercise the actual hourly scheduler with one engaged reader in the test database.
	sqltest.Require(t, store.ConfigureFeedSystem(ctx, feeddata.SystemConfiguration{Anchor: "09:00"}))
	snapshot, err := store.FeedSnapshot(ctx, nil, 1)
	sqltest.Require(t, err)
	post := snapshot.Posts[0].ID
	_, err = store.MarkFeedSeen(ctx, feeddata.SeenRequest{PostIDs: []string{post}})
	sqltest.Require(t, err)
	like := feeddata.Reaction("like")
	_, err = store.SetFeedReaction(ctx, post, &like)
	sqltest.Require(t, err)
	schedule, err := store.FeedSchedule(ctx)
	sqltest.Require(t, err)
	tomorrow := time.Now().UTC().AddDate(0, 0, 1)
	slot, err := schedule.NextCandidate(time.Date(tomorrow.Year(), tomorrow.Month(), tomorrow.Day(), 13, 0, 0, 0, time.UTC))
	sqltest.Require(t, err)
	sqltest.Require(t, store.TickFeedAt(ctx, []string{"fixture"}, func() time.Time { return slot.OpensAt }))
	status, err := store.FeedStatus(ctx, true)
	sqltest.Require(t, err)
	if status.ActiveRun == nil || status.ActiveRun.Trigger != feeddata.TriggerScheduled || status.LastScheduleSlot == nil || status.LastScheduleSlot.Lane != feeddata.LanePulse {
		t.Fatalf("hourly pulse not admitted: %+v", status.LastScheduleSlot)
	}
	return *status.ActiveRun, slot.OpensAt
}

func TestHourlyPulseNoNewStorySettlesOnce(t *testing.T) {
	for _, seat := range []string{"pulse_picker", "pulse_picker_with_beat", "correspondent", "searched"} {
		t.Run(seat, func(t *testing.T) {
			store, ctx := sqltest.Database(t)
			sqltest.TaskMovePrimary(t, store)
			run, at := admitHourlyPulse(t, store)
			work := sqltest.LeaseFeed(t, store, run)
			var attempts atomic.Int32
			fixture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				n := attempts.Add(1)
				var req struct {
					Messages []struct{ Role, Content string }
				}
				if err := sqltest.DecodeModelFixture(r.Body, &req); err != nil {
					t.Error(err)
				}
				user := slices.IndexFunc(req.Messages, func(m struct{ Role, Content string }) bool { return m.Role == "user" })
				if user == -1 || !strings.Contains(req.Messages[user].Content, `"published24h":0`) || strings.Contains(req.Messages[user].Content, "recentMisses") {
					t.Errorf("missing zero count or unexpected misses at turn %d", n)
				}
				answer := obj{"reason": "no_new_story"}
				if (seat == "correspondent" || seat == "searched") && n == 1 {
					answer = obj{"beat": "web", "interest": "wetland", "reason": "wetland survey"}
				} else if seat == "searched" && n == 2 {
					sendTool(w, "2", "browser.search", obj{"primary_query": obj{"query": "wetland", "language_code": "en"}, "time_sensitivity": "recent_3d"})
					return
				} else if seat == "searched" {
					answer["topic"] = "a different topic"
				} else if seat == "pulse_picker_with_beat" {
					answer["beat"] = "web"
				}
				sendTool(w, fmt.Sprint(n), "feed.finish_step", obj{"output": answer})
			}))
			defer fixture.Close()
			runtime := sqltest.NewRuntime(store, inference.Config{Endpoint: fixture.URL, Model: "fixture"}, nil, nil, nil, nil)
			runtime.SetSearcher(web.SearchFunc(func(context.Context, web.Query) (web.Response, error) {
				if seat != "searched" {
					t.Error("unexpected fallback search")
				}
				return web.Response{}, nil
			}))
			runtime.SetPublicReader(func(context.Context, string) (publicweb.Page, error) {
				t.Error("unexpected fallback read")
				return publicweb.Page{}, nil
			})
			sqltest.Require(t, runtime.Editorial().Execute(ctx, work))
			sqltest.Require(t, store.TickFeedAt(ctx, []string{"fixture"}, func() time.Time { return at.Add(time.Minute) }))
			runs, err := store.FeedRuns(ctx)
			sqltest.Require(t, err)
			want := int32(1)
			if seat == "correspondent" {
				want++
			} else if seat == "searched" {
				want = 3
			}
			if attempts.Load() != want || len(runs) != 1 || runs[0].ID != run.ID || runs[0].State != "empty" ||
				runs[0].TerminalReason != "no_new_story" || len(runs[0].PostIDs) != 0 || runs[0].Error != "" ||
				slices.Contains(runs[0].Warnings, "no_new_story") {
				t.Fatalf("attempts=%d runs=%+v", attempts.Load(), runs)
			}
			plan, err := store.FeedEditorialPlan(ctx, work)
			sqltest.Require(t, err)
			if seat == "searched" {
				if len(plan.RecentMisses) != 1 || plan.RecentMisses[0].Topic != "wetland" ||
					plan.RecentMisses[0].Reason != "no_new_story" || !plan.RecentMisses[0].At.Equal(runs[0].UpdatedAt) {
					t.Fatalf("missing original researched assignment: %+v", plan.RecentMisses)
				}
			} else if len(plan.RecentMisses) != 0 {
				t.Fatalf("unresearched assignment counted: %+v", plan.RecentMisses)
			}
		})
	}
}

func TestFeedSnapshotIncludesWholeBusyDay(t *testing.T) {
	store, ctx := sqltest.Database(t)
	sqltest.Require(t, store.Write(ctx, func(tx *common.Tx) error {
		_, err := tx.ExecContext(ctx, `WITH RECURSIVE series(n) AS (
			VALUES(1) UNION ALL SELECT n+1 FROM series WHERE n<35
		) INSERT INTO feed_posts(post_id,origin,title,body,published_at)
		SELECT 'post-'||n,'generated','title '||n,'body',CASE WHEN n=35 THEN ?1 ELSE utc_now() END FROM series`,
			common.TimeBind(time.Now().Add(-25*time.Hour)))
		if err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, "INSERT INTO feed_post_reads(post_id) VALUES('post-1')"); err != nil {
			return err
		}
		coverage, _, _, err := feedstore.SnapshotFeedInputs(ctx, tx, feeddata.TriggerScheduled)
		for _, c := range coverage {
			if c.Seen != (c.Title == "title 1") {
				t.Errorf("wrong seen state: %s", c.Title)
			}
		}
		if len(coverage) != 34 || slices.ContainsFunc(coverage, func(c feeddata.Coverage) bool { return c.Title == "title 35" }) {
			t.Errorf("unexpected coverage for a busy day: %d posts", len(coverage))
		}
		return err
	}))
}

func TestFeedSinglePassPublication(t *testing.T) {
	for _, trigger := range []string{feeddata.TriggerScheduled, feeddata.TriggerVisit, feeddata.TriggerRegenerate} {
		t.Run(trigger, func(t *testing.T) {
			store, ctx := sqltest.Database(t)
			primary := sqltest.TaskMovePrimary(t, store)
			var run feeddata.Run
			if trigger == feeddata.TriggerScheduled {
				run, _ = admitHourlyPulse(t, store)
			} else {
				sqltest.Require(t, store.Write(ctx, func(tx *common.Tx) error {
					var err error
					run, err = feedstore.SubmitFeedRun(ctx, tx, feeddata.RunRequest{ID: recorderr.NewID(), SessionID: primary.ID, Instruction: feeddata.ScheduledBrief, Model: "fixture"}, feedstore.FeedAdmission{Trigger: feeddata.TriggerRegenerate})
					if err == nil && trigger == feeddata.TriggerVisit {
						_, err = tx.ExecContext(ctx, `UPDATE feed_runs SET trigger_kind='visit',visit_date='2026-01-02' WHERE work_id=?`, run.ID)
					}
					return err
				}))
			}
			work := sqltest.LeaseFeed(t, store, run)
			if trigger == feeddata.TriggerScheduled {
				// Seed an editor projection, then change only the read streak. All
				// seats must see the new strength without another model call.
				_, err := store.Pool.ExecContext(ctx, `INSERT INTO feed_posts(post_id,origin,title,body,published_at)
					VALUES ('vote','generated','森林生态','a',?1),('s1','generated','森林一','b',utc_now()),
					('s2','generated','森林二','c',utc_now()),('s3','generated','森林三','d',utc_now())`, common.TimeBind(time.Now().Add(-4*time.Hour)))
				sqltest.Require(t, err)
				love := feeddata.Reaction("love")
				_, err = store.SetFeedReaction(ctx, "vote", &love)
				sqltest.Require(t, err)
				plan, err := store.FeedEditorialPlan(ctx, work)
				sqltest.Require(t, err)
				taste, err := store.FeedTaste(ctx, work, plan.PromptRevision)
				sqltest.Require(t, err)
				saved, err := store.SaveFeedTaste(ctx, work, taste.Input, []feeddata.TasteNote{
					{Subject: "森林", Angle: "物种调查", Scope: "subject", Stance: "more", EvidenceIDs: []string{"reaction:vote"}},
				})
				sqltest.Require(t, err)
				if !saved {
					t.Fatal("taste was not saved")
				}
				_, err = store.MarkFeedSeen(ctx, feeddata.SeenRequest{PostIDs: []string{"s1", "s2", "s3"}})
				sqltest.Require(t, err)
			}
			var reads, searches, attempts, audits atomic.Int32
			topics := []string{"pond", "lake", "river"}
			pulse := trigger != feeddata.TriggerRegenerate
			fixture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req struct {
					Messages []struct {
						Role, Content string
						Calls         []json.RawMessage `json:"tool_calls"`
					}
					Tools []struct {
						Function struct {
							Name       string
							Parameters json.RawMessage
						}
					}
				}
				if err := sqltest.DecodeModelFixture(r.Body, &req); err != nil || len(req.Messages) < 2 {
					t.Errorf("request %v", err)
					http.Error(w, "shape", 400)
					return
				}
				var pkt packet
				n := 0
				topic := ""
				for _, m := range req.Messages {
					if m.Role == "user" && json.Valid([]byte(m.Content)) {
						var p packet
						if json.Unmarshal([]byte(m.Content), &p) == nil {
							pkt = p
							n = 0
							if p.Assignment.Topic != "" {
								topic = p.Assignment.Topic
							}
						}
					}
					n += len(m.Calls)
				}
				for _, def := range req.Tools {
					switch def.Function.Name {
					case "browser.act", "browser.browse", "browser.manage_windows":
						t.Error("interactive browser enabled")
					}
				}
				if trigger == feeddata.TriggerScheduled && (pkt.Stage == "" || pkt.Stage == "research" || pkt.Stage == "draft") {
					notes := pkt.Taste
					if pkt.Stage == "" {
						notes = pkt.Feed.TasteNotes
					}
					if len(notes) != 1 || notes[0].Strength != "weak" || notes[0].Subject != "森林" || len(notes[0].EvidenceIDs) != 0 {
						t.Errorf("unexpected %s taste %+v", pkt.Stage, notes)
					}
				}
				if pkt.Stage == "media" || pkt.Stage == "sources" || pkt.Stage == "taste" || pkt.Stage == "repair" {
					for _, def := range req.Tools {
						if def.Function.Name == "feed.finish_step" && (strings.Contains(string(def.Function.Parameters), `"output"`) || !strings.Contains(string(def.Function.Parameters), pkt.Draft)) {
							t.Error("file submission did not bind its own path")
						}
					}
				}
				if n > 0 && (pkt.Stage == "draft" || pkt.Stage == "media" || pkt.Stage == "sources" || pkt.Stage == "taste" || pkt.Stage == "repair" || pkt.Stage == "select") {
					if len(req.Tools) != 1 || req.Tools[0].Function.Name != "feed.finish_step" || !strings.Contains(req.Messages[len(req.Messages)-1].Content, "path") {
						t.Errorf("%s did not switch to submission", pkt.Stage)
					}
				}
				seq := attempts.Add(1)
				send := func(name string, args any) { sendTool(w, fmt.Sprint(seq), name, args) }
				output := func(v obj) { send("feed.finish_step", obj{"output": v}) }
				finish := func(path string) { send("feed.finish_step", obj{"path": path}) }
				write := func(path string, v any) {
					raw, _ := json.Marshal(v)
					send("feed.write_file", obj{"path": path, "content": string(raw)})
				}
				if n > 0 && strings.Contains(req.Messages[len(req.Messages)-1].Content, `"error":`) {
					t.Errorf("%s %d failed %.350s", pkt.Stage, n, req.Messages[len(req.Messages)-1].Content)
				}
				switch pkt.Stage {
				case "":
					if pulse {
						output(obj{"beat": "web", "interest": "pond", "reason": "湿地观测"})
						return
					}
					var tasks []obj
					for _, key := range topics {
						tasks = append(tasks, obj{"beat": "web", "topic": key, "angle": "生态观测"})
					}
					output(obj{"assignments": tasks})
				case "research":
					if pulse && n == 4 {
						last := req.Messages[len(req.Messages)-1]
						if pkt.Draft != "" || len(req.Tools) != 1 || req.Tools[0].Function.Name != "feed.finish_step" ||
							strings.Contains(string(req.Tools[0].Function.Parameters), "path") ||
							!strings.Contains(string(req.Tools[0].Function.Parameters), `"notes"`) ||
							last.Role != "user" || !strings.Contains(last.Content, `{"output":{"notes":`) {
							t.Error("missing notes-only delivery after gathering")
						}
						if trigger == feeddata.TriggerScheduled {
							// Repeat a browser call from history on the delivery turn.
							// It must be rejected without another read, then corrected.
							send("browser.open", obj{"url_id": web.SourceID(storyURL(topic))})
							return
						}
					}
					if !pulse && topic == "river" && n >= 2 {
						if n < 4 {
							send("browser.find", obj{"url_id": storyURL(topic), "pattern": "候鸟"})
							return
						}
						if len(req.Tools) != 1 || req.Tools[0].Function.Name != "feed.finish_step" || !strings.Contains(req.Messages[len(req.Messages)-1].Content, "取材已结束") {
							t.Error("missing report delivery turn")
						}
						output(obj{"findings": []obj{{"synthesis": "候鸟栖息 " + topic, "sources": storySources(topic, false)}}})
						return
					}
					switch n {
					case 0:
						send("browser.search", obj{"primary_query": obj{"query": topic, "language_code": "zh"}, "time_sensitivity": "recent_90d"})
					case 1:
						send("browser.open", obj{"url_id": web.SourceID(storyURL(topic))})
					case 2:
						if pulse {
							send("browser.find", obj{"url_id": storyURL(topic), "pattern": "候鸟"})
							return
						}
						write(pkt.Report, obj{"findings": []obj{{"synthesis": "候鸟栖息 " + topic, "sources": storySources(topic, topic != "river")}}})
					case 3:
						if pulse {
							send("browser.lookup_citation_url", obj{"url_id": web.SourceID(storyURL(topic))})
						} else {
							finish(pkt.Report)
						}
					default:
						output(obj{"notes": "候鸟栖息"})
					}
				case "draft":
					if pulse && (pkt.Style != promptdata.Block("feed/taste-guide") || string(pkt.Material) != `{"notes":"候鸟栖息"}`) {
						t.Error("draft missing notes or short-form guide")
					}
					if n > 0 {
						finish(pkt.Draft)
						return
					}
					bad := !pulse && topic != "river"
					body := topic + " [候鸟](" + storyURL(topic) + ")"
					if bad {
						body += "[误引](" + fabricated + ")"
					}
					doc := obj{"posts": []obj{{"title": "观察 " + topic, "category": "生态", "body_md": body, "why_did_i_see_this": "关注湿地", "sources": storySources(topic, bad), "time_sensitivity": "recent_3d"}}}
					if !pulse && topic != "pond" {
						output(doc)
					} else {
						write(pkt.Draft, doc)
					}
				case "sources":
					if topic == "" {
						t.Error("prior draft missing from conversation")
					}
					if !pulse && topic != "river" && n == 0 {
						if !strings.Contains(string(pkt.Audit), fabricated) {
							t.Errorf("missing audit %s", pkt.Audit)
						}
						audits.Add(1)
						if topic == "pond" {
							send("feed.update_draft", obj{"post_index": 0, "changes": obj{"sources": storySources(topic, false), "body_md": topic + " [候鸟](" + storyURL(topic) + ")"}})
							return
						}
					}
					finish(pkt.Draft)
				case "media", "taste":
					if pulse && pkt.Stage == "taste" && (pkt.Style != promptdata.Block("feed/taste-guide") || !strings.Contains(string(pkt.Drafts), `"body_chars":7`)) {
						t.Error("taste missing latest visible length or short-form guide")
					}
					if topic == "pond" && n == 0 {
						changes := obj{"media": []string{}}
						if pkt.Stage == "taste" {
							changes = obj{"title": "观察 pond 细节"}
						}
						send("feed.update_draft", obj{"post_index": 0, "changes": changes})
						return
					}
					finish(pkt.Draft)
				case "select":
					if pulse {
						t.Error("Pulse reached editor")
					}
					if n > 0 {
						finish(pkt.Selection)
						return
					}
					write(pkt.Selection, obj{"selected": []int{0, 1, 2}, "flags": []obj{{"id": 0, "defect": "具体化标题"}}})
				case "repair":
					if n == 0 {
						send("feed.update_draft", obj{"changes": obj{"0": obj{"title": "候鸟回到湿地"}}})
						return
					}
					finish(pkt.Draft)
				default:
					t.Errorf("unknown stage %s", pkt.Stage)
					http.Error(w, "stage", 400)
				}
			}))
			defer fixture.Close()
			runtime := sqltest.NewRuntime(store, inference.Config{Endpoint: fixture.URL, Model: "fixture"}, nil, nil, nil, nil)
			runtime.SetSearcher(web.SearchFunc(func(_ context.Context, q web.Query) (web.Response, error) {
				searches.Add(1)
				if !slices.Contains(topics, q.Query) || q.TimeSensitivity != "recent_90d" {
					t.Errorf("query %+v", q)
				}
				return web.Response{Query: q.Query, Results: []web.Result{{URL: storyURL(q.Query), Title: q.Query}}}, nil
			}))
			runtime.SetPublicReader(func(_ context.Context, url string) (publicweb.Page, error) {
				reads.Add(1)
				text := "候鸟返回湿地。"
				p := publicweb.Page{Version: 1, URL: url, FinalURL: url, RetrievedAt: time.Now().UTC(), Status: "success", Complete: true, Title: "湿地", MediaType: "text/plain", Paragraphs: []publicweb.Paragraph{{Index: 1, Text: text}}, ResponseBytes: len(text), ResponseDigest: publicweb.Digest([]byte(text))}
				raw, _ := json.Marshal(p)
				p.Digest = publicweb.Digest(raw)
				return p, nil
			})
			sqltest.Require(t, runtime.Editorial().Execute(ctx, work))
			settled, err := fixtureRun(store, ctx, work.ID)
			sqltest.Require(t, err)
			want := 3
			if pulse {
				want = 1
			}
			if len(settled.PostIDs) != want || int(reads.Load()) != want || int(searches.Load()) != want || settled.TerminalReason != "" {
				t.Fatalf("posts=%d reads=%d searches=%d state=%s reason=%q warnings=%v metrics=%.300s", len(settled.PostIDs), reads.Load(), searches.Load(), settled.State, settled.TerminalReason, settled.Warnings, settled.StageMetrics)
			}
			if !pulse {
				var reports int
				sqltest.Require(t, store.Pool.QueryRowContext(ctx, `SELECT count(*) FROM feed_records WHERE work_id=? AND record_id GLOB 'files/*/report' AND json_array_length(payload_json,'$.content.findings')>0`, run.ID).Scan(&reports))
				if reports != 3 {
					t.Fatalf("report files = %d", reports)
				}
			}
			if !pulse && (audits.Load() != 2 || !slices.Contains(settled.Warnings, "unobserved_url_stripped")) {
				t.Fatal(audits.Load(), settled.Warnings)
			}
			var metrics []struct {
				Stage          string
				InferenceCount int32
			}
			sqltest.Require(t, json.Unmarshal(settled.StageMetrics, &metrics))
			counts := map[string]int{}
			for _, v := range metrics {
				counts[v.Stage]++
			}
			if metrics[len(metrics)-1].InferenceCount != attempts.Load() {
				t.Fatal("wrong totals", counts, attempts.Load())
			}
			wantCorrespondent := 12
			if trigger == feeddata.TriggerScheduled {
				wantCorrespondent++ // one submission correction
			}
			if pulse && (counts["pulse_picker"] != 1 || counts["correspondent"] != wantCorrespondent || len(counts) != 3) || !pulse && (counts["reporter"] != 13 || counts["writer"] != 16 || counts["assignment_desk"] != 1 || counts["editor"] != 4 || len(counts) != 5) {
				t.Fatal("seat attempts", counts)
			}
			for i, id := range settled.PostIDs {
				post, err := store.FeedPost(ctx, id)
				sqltest.Require(t, err)
				if pulse && (post.Title != "观察 pond 细节" || settled.State != "ready" || settled.Trigger != trigger) {
					t.Fatal("missing published taste revision", post.Title, settled.State, settled.Trigger)
				}
				if strings.Contains(post.Body, fabricated) || len(post.Sources) != 1 || post.SourceURL != storyURL(topics[i]) || i == 1 && !strings.Contains(post.Body, "误引") || i == 0 && !pulse && post.Title != "候鸟回到湿地" {
					t.Fatalf("published %+v", post)
				}
				if i == 0 && post.Sources[0].Published != "" || i > 0 && post.Sources[0].Published != "2010-02-01" {
					t.Fatal("date overwritten", post)
				}
			}
			sqltest.Require(t, store.Write(ctx, func(tx *common.Tx) error {
				coverage, _, _, err := feedstore.SnapshotFeedInputs(ctx, tx, feeddata.TriggerScheduled)
				if err != nil {
					return err
				}
				for _, topic := range topics[:want] {
					if !slices.ContainsFunc(coverage, func(c feeddata.Coverage) bool {
						return c.Topic == topic && c.SourceURL == storyURL(topic)
					}) {
						t.Errorf("published assignment %q missing from next snapshot", topic)
					}
				}
				return nil
			}))
		})
	}
}

func TestPulsePublishesSecondStoryOnWeakTopic(t *testing.T) {
	store, ctx := sqltest.Database(t)
	sqltest.TaskMovePrimary(t, store)
	run, _ := admitHourlyPulse(t, store)
	work := sqltest.LeaseFeed(t, store, run)
	plan, err := store.FeedEditorialPlan(ctx, work)
	sqltest.Require(t, err)
	plan.TasteNotes = []feeddata.TasteNote{{Subject: "航天", Stance: "more", Strength: "weak"}}
	draft := feeddata.Draft{Title: "第二颗卫星", Body: "本次入轨。", Why: "新数据。"}
	sqltest.SaveScopedEditorialCheckpoint(t, store, work, plan, map[string]any{"stories": []any{
		obj{"draft": draft, "assignment": obj{"topic": "航天发射"}},
	}})
	// Simulate another publication after the picker has frozen its snapshot.
	_, err = store.Pool.ExecContext(ctx, `INSERT INTO feed_posts(post_id,origin,title,body) VALUES('other','generated','航天项目进展','第一次入轨')`)
	sqltest.Require(t, err)
	raw, err := json.Marshal(feeddata.Publication{Drafts: []feeddata.Draft{draft}})
	sqltest.Require(t, err)
	sqltest.Require(t, store.Finish(ctx, work, string(raw), ""))
	settled, err := fixtureRun(store, ctx, run.ID)
	sqltest.Require(t, err)
	if len(settled.PostIDs) != 1 || settled.State != "ready" || settled.TerminalReason != "" || len(settled.Warnings) != 0 {
		t.Fatalf("unexpected result %+v", settled)
	}
}

func TestPulseFactsSurviveReclaim(t *testing.T) {
	store, ctx := sqltest.Database(t)
	primary := sqltest.TaskMovePrimary(t, store)
	now := time.Now().UTC().Truncate(time.Second)
	// Vary completion time independently of creation and update order.
	for _, age := range []int{25, 4, 3, -1, 8, 9, 5, 6, 2, 7, 1} {
		id := fmt.Sprintf("miss-%d", age)
		run, err := store.SubmitFeedRun(ctx, feeddata.RunRequest{ID: id, SessionID: primary.ID, Model: "fixture", Instruction: "test"})
		sqltest.Require(t, err)
		work := sqltest.LeaseFeed(t, store, run)
		_, err = store.Pool.ExecContext(ctx, `UPDATE feed_runs SET trigger_kind='visit',visit_date=? WHERE work_id=?`, now.AddDate(0, 0, -age).Format(time.DateOnly), id)
		sqltest.Require(t, err)
		sqltest.Require(t, store.SaveFeedRecord(ctx, work, "input/correspondent/research", json.RawMessage(fmt.Sprintf(`{"assignment":{"topic":%q,"angle":"private"}}`, id))))
		sqltest.Require(t, store.SaveFeedRecord(ctx, work, "reading/correspondent", json.RawMessage(`{"searches":[{"count":0}]}`)))
		sqltest.SaveScopedEditorialCheckpoint(t, store, work, feeddata.Plan{}, obj{"terminalReason": "window_empty"})
		sqltest.Require(t, store.Finish(ctx, work, `{"drafts":[]}`, ""))
		_, err = store.Pool.ExecContext(ctx, `UPDATE work_items SET terminalized_at=? WHERE work_id=?`, common.TimeBind(now.Add(-time.Duration(age)*time.Hour)), id)
		sqltest.Require(t, err)
	}
	edition, err := store.RegenerateFeed(ctx, "edition", []string{"fixture"}, "")
	sqltest.Require(t, err)
	editionWork := sqltest.LeaseFeed(t, store, edition)
	first := feeddata.Draft{Title: "第一篇", Body: "一", Why: "一"}
	second := feeddata.Draft{Title: "第二篇", Body: "二", Why: "二"}
	sqltest.SaveScopedEditorialCheckpoint(t, store, editionWork, feeddata.Plan{}, obj{"stories": []obj{{"draft": first}, {"draft": second}}})
	publication, err := json.Marshal(feeddata.Publication{Drafts: []feeddata.Draft{first, second}})
	sqltest.Require(t, err)
	sqltest.Require(t, store.Finish(ctx, editionWork, string(publication), ""))
	_, err = store.Pool.ExecContext(ctx, `INSERT INTO feed_posts(post_id,origin,title,body,published_at) VALUES
		('old','generated','old','old',?1),('future','generated','future','future',?2)`, common.TimeBind(now.Add(-25*time.Hour)), common.TimeBind(now.Add(time.Hour)))
	sqltest.Require(t, err)
	run, _ := admitHourlyPulse(t, store)
	work := sqltest.LeaseFeed(t, store, run)
	plan, err := store.FeedEditorialPlan(ctx, work)
	sqltest.Require(t, err)
	if plan.PulseFacts == nil || plan.Published24h != 2 || len(plan.RecentMisses) != 8 {
		t.Fatalf("unexpected facts: %+v", plan.PulseFacts)
	}
	for i, m := range plan.RecentMisses {
		if m.Topic != fmt.Sprintf("miss-%d", i+1) || m.Reason != "window_empty" || !m.At.Equal(now.Add(-time.Duration(i+1)*time.Hour)) {
			t.Fatalf("miss %d: %+v", i, m)
		}
	}
	raw, err := json.Marshal(plan)
	sqltest.Require(t, err)
	generation, err := json.Marshal(obj{"version": feeddata.DeskVersion})
	sqltest.Require(t, err)
	sqltest.Require(t, store.SaveDesk(ctx, work, feeddata.Desk{Plan: raw, Generation: generation}))
	// Change both live inputs and let the old worker's lease expire.
	_, err = store.Pool.ExecContext(ctx, `UPDATE feed_posts SET published_at=utc_now() WHERE post_id='old';
		UPDATE work_items SET terminalized_at=?1 WHERE work_id='miss-1';
		UPDATE work_executions SET lease_expires_at=?1 WHERE work_id=?2`, common.TimeBind(now.Add(-25*time.Hour)), work.ID)
	sqltest.Require(t, err)
	reopened, err := sqlite.Open(ctx, os.Getenv("SPROUT_TEST_DATABASE_PATH"), policies.New())
	sqltest.Require(t, err)
	defer reopened.Close()
	reclaimed, err := reopened.Claim(ctx, "new-owner", time.Minute)
	sqltest.Require(t, err)
	desk, err := feed.DeskFor(reclaimed.Resume)
	sqltest.Require(t, err)
	var frozen feeddata.Plan
	sqltest.Require(t, json.Unmarshal(desk.Plan, &frozen))
	fresh, err := reopened.FeedEditorialPlan(ctx, reclaimed)
	sqltest.Require(t, err)
	if reclaimed.ID != work.ID || reclaimed.Generation <= work.Generation || fresh.PulseFacts == nil || fresh.Published24h != 3 ||
		len(fresh.RecentMisses) != 8 || fresh.RecentMisses[0].Topic != "miss-2" || frozen.PulseFacts == nil ||
		!frozen.Edition.At.Equal(plan.Edition.At) || frozen.Published24h != 2 || !slices.Equal(frozen.RecentMisses, plan.RecentMisses) {
		t.Fatalf("reclaimed facts: %+v, fresh: %+v", frozen.PulseFacts, fresh.PulseFacts)
	}
}

func TestPulseCorrespondentChangesPublishedTopic(t *testing.T) {
	store, ctx := sqltest.Database(t)
	sqltest.TaskMovePrimary(t, store)
	run, _ := admitHourlyPulse(t, store)
	work := sqltest.LeaseFeed(t, store, run)
	var turns atomic.Int32
	fixture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := turns.Add(1)
		finish := func(v obj) { sendTool(w, fmt.Sprint(n), "feed.finish_step", obj{"output": v}) }
		switch n {
		case 1:
			finish(obj{"beat": "web", "interest": "航天", "reason": "新进展"})
		case 2:
			sendTool(w, "2", "browser.search", obj{"primary_query": obj{"query": "咖啡", "language_code": "zh"}, "time_sensitivity": "recent_3d"})
		case 3:
			finish(obj{"notes": "新品种公开", "topic": "咖啡"})
		case 4:
			finish(obj{"posts": []obj{{"title": "X-17", "category": "Y-21", "body_md": "Z-22", "why_did_i_see_this": "新品种", "sources": []obj{}, "time_sensitivity": "recent_3d"}}})
		default:
			sendTool(w, fmt.Sprint(n), "feed.finish_step", obj{"path": "/feed/correspondent/draft.json"})
		}
	}))
	defer fixture.Close()
	rt := sqltest.NewRuntime(store, inference.Config{Endpoint: fixture.URL, Model: "fixture"}, nil, nil, nil, nil)
	rt.SetSearcher(web.SearchFunc(func(context.Context, web.Query) (web.Response, error) {
		return web.Response{Results: []web.Result{{Title: "新品种", URL: storyURL("coffee")}}}, nil
	}))
	rt.SetPublicReader(func(context.Context, string) (publicweb.Page, error) {
		t.Error("unexpected page read")
		return publicweb.Page{}, nil
	})
	sqltest.Require(t, rt.Editorial().Execute(ctx, work))
	settled, err := fixtureRun(store, ctx, run.ID)
	sqltest.Require(t, err)
	if len(settled.PostIDs) != 1 {
		t.Fatalf("publication: %+v", settled)
	}
	var draftTopic, icon string
	sqltest.Require(t, store.Pool.QueryRowContext(ctx, `SELECT payload_json->>'$.assignment.topic',icon FROM feed_records
		JOIN feed_posts ON feed_work_id=work_id WHERE work_id=? AND record_id='input/correspondent/draft'`, work.ID).Scan(&draftTopic, &icon))
	if draftTopic != "咖啡" || icon != "hot_beverage" {
		t.Fatalf("draft topic %s, icon %s", draftTopic, icon)
	}
	like := feeddata.Reaction("like")
	_, err = store.SetFeedReaction(ctx, settled.PostID, &like)
	sqltest.Require(t, err)
	next, err := store.RegenerateFeed(ctx, "next", []string{"fixture"}, "")
	sqltest.Require(t, err)
	nextWork := sqltest.LeaseFeed(t, store, next)
	plan, err := store.FeedEditorialPlan(ctx, nextWork)
	sqltest.Require(t, err)
	taste, err := store.FeedTaste(ctx, nextWork, plan.PromptRevision)
	sqltest.Require(t, err)
	if len(plan.Coverage) != 1 || plan.Coverage[0].Topic != "咖啡" || len(taste.Posts) != 1 || taste.Posts[0].Coverage.Topic != "咖啡" {
		t.Fatalf("coverage %+v, taste %+v", plan.Coverage, taste.Posts)
	}
}
