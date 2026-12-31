package feed_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	toolspkg "github.com/dearsprout/sprout/internal/bootstrap/tools"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	feeddata "github.com/dearsprout/sprout/internal/features/feed/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/job"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	server "github.com/dearsprout/sprout/internal/transport/http"
)

func TestFeedTasteUsesSeparateInputsAndRejectsWithdrawnEvidence(t *testing.T) {
	store, ctx := sqltest.Database(t)
	primary, err := store.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	session, err := store.CreateSession(ctx, chatdata.SessionInput{Title: "Side chat", Kind: chatdata.SessionSideChat, Mode: chatdata.SessionFork, SourceSessionID: primary.ID})
	sqltest.Require(t, err)
	const private = "唯独不要复述这条会话的原话"
	const side = "side-chat-canary"
	_, err = store.Submit(ctx, workdata.Submission{ID: recorderr.NewID(), SessionID: primary.ID, Kind: "chat", Text: private})
	sqltest.Require(t, err)
	_, err = store.Submit(ctx, workdata.Submission{ID: recorderr.NewID(), SessionID: session.ID, Kind: "chat", Text: side})
	sqltest.Require(t, err)
	_, err = store.Pool.ExecContext(ctx, `INSERT INTO feed_posts(post_id,origin,title,body) VALUES('test-taste','generated','Rust 工具链更新','旧内容')`)
	sqltest.Require(t, err)
	_, err = store.Submit(ctx, workdata.Submission{
		ID: recorderr.NewID(), SessionID: primary.ID, Kind: "chat", FeedPostID: "test-taste", Text: "以后多看这种编译器升级细节。",
	})
	sqltest.Require(t, err)
	run, err := store.SubmitFeedRun(ctx, feeddata.RunRequest{
		ID: "taste-test-job", SessionID: primary.ID, Model: "fixture", Instruction: "A test draft",
	})
	sqltest.Require(t, err)
	work := sqltest.LeaseFeed(t, store, run)
	plan, err := store.FeedEditorialPlan(ctx, work)
	sqltest.Require(t, err)
	body, err := json.Marshal(plan)
	sqltest.Require(t, err)
	if strings.Contains(string(body), private) || strings.Contains(string(body), side) {
		t.Fatalf("editorial plan contains a transcript: %s", body)
	}
	taste, err := store.FeedTaste(ctx, work, plan.PromptRevision)
	sqltest.Require(t, err)
	var observation string
	for _, entry := range taste.Input.Observations {
		if strings.Contains(entry.Text, side) {
			t.Fatalf("side chat was passed to taste: %+v", entry)
		}
		if entry.Kind == "discussion" {
			observation = entry.ID
		}
	}
	if observation == "" || len(taste.Input.Observations) != 2 {
		t.Fatalf("missing separate discussion/main-chat evidence: %+v", taste)
	}
	notes := []feeddata.TasteNote{
		{Subject: "Rust 工具链", Angle: "兼容性影响", Scope: "subject", Stance: "more", EvidenceIDs: []string{observation}},
		{Subject: "Rust 工具链", Angle: "编译器升级细节", Scope: "subject", Stance: "more", EvidenceIDs: []string{observation}},
	}
	stored, err := store.SaveFeedTaste(ctx, work, taste.Input, notes)
	sqltest.Require(t, err)
	current, err := store.FeedTaste(ctx, work, plan.PromptRevision)
	sqltest.Require(t, err)
	if !stored || !current.Cached || len(current.Result) != 1 || current.Result[0].Angle != "兼容性影响" {
		t.Fatalf("literal transcript survived or cache was not reused: %+v", current)
	}
	var message string
	sqltest.Require(t, store.Pool.QueryRowContext(ctx, `SELECT discussion_message_id FROM feed_events
		WHERE post_id='test-taste' AND kind='discussion_recorded'`).Scan(&message))
	sqltest.Require(t, store.DeleteMessage(ctx, primary.ID, message))
	fresh, err := store.FeedTaste(ctx, work, plan.PromptRevision)
	sqltest.Require(t, err)
	stored, err = store.SaveFeedTaste(ctx, work, taste.Input, notes)
	sqltest.Require(t, err)
	if fresh.Cached || len(fresh.Input.Observations) != 1 || stored {
		t.Fatalf("withdrawn discussion still authorizes stale taste: %+v", fresh)
	}
}

func seedReadingView(t *testing.T, s *sqlite.Store, id string, posts ...string) feeddata.ReadingView {
	t.Helper()
	ctx := t.Context()
	_, err := s.Pool.ExecContext(ctx, `INSERT INTO feed_reading_views(view_id,time_zone,is_ranked,revision,expires_at)
 SELECT ?,time_zone,0,coalesce((SELECT max(revision) FROM feed_events),0),? FROM feed_schedule`, id, common.TimeBind(time.Now().Add(time.Hour)))
	sqltest.Require(t, err)
	for i, post := range posts {
		_, err = s.Pool.ExecContext(ctx, `INSERT INTO feed_reading_positions(view_id,position,post_id) VALUES(?,?,?)`, id, i+1, post)
		sqltest.Require(t, err)
	}
	page, err := s.FeedReading(ctx, id, 0, 0, 1)
	sqltest.Require(t, err)
	return page.View
}

func TestFeedReadingKeepsOldPositionsAndReturnsNewPostsSeparately(t *testing.T) {
	store, ctx := sqltest.Database(t)
	now := time.Now().UTC()
	_, err := store.Pool.ExecContext(ctx, `UPDATE feed_posts SET published_at=(strftime('%Y-%m-%d %H:%M:%f', 'now', '-30 days') || '000000+00:00') WHERE origin='intro'`)
	sqltest.Require(t, err)
	add := func(id string, at time.Time, editorial feeddata.Editorial) {
		t.Helper()
		_, err := store.Pool.ExecContext(ctx, `INSERT INTO feed_posts(post_id,origin,title,body,published_at,editorial_json)
			VALUES(?1,'generated',?1,'text',?2,?3)`, id, common.TimeBind(at), common.JsonBind(editorial))
		sqltest.Require(t, err)
	}
	add("seen-new", now.Add(-2*time.Minute), feeddata.Editorial{})
	add("unseen-old", now.Add(-3*time.Minute), feeddata.Editorial{})
	_, err = store.MarkFeedSeen(ctx, feeddata.SeenRequest{PostIDs: []string{"seen-new"}})
	sqltest.Require(t, err)
	view := seedReadingView(t, store, "reading-order", "unseen-old", "seen-new")
	first, err := store.FeedReading(ctx, view.ID, 0, 0, 1)
	sqltest.Require(t, err)
	if first.Posts[0].ID != "unseen-old" || first.NextAfter == 0 || first.Posts[0].LocalDay == "" {
		t.Fatalf("reading rank missing: %+v", first)
	}
	_, err = store.MarkFeedSeen(ctx, feeddata.SeenRequest{PostIDs: []string{"unseen-old"}})
	sqltest.Require(t, err)
	add("arriving", now, feeddata.Editorial{})
	_, err = store.Pool.ExecContext(ctx, `INSERT INTO feed_events(kind,post_id) VALUES('post_published','arriving')`)
	sqltest.Require(t, err)
	later, err := store.FeedReading(ctx, view.ID, first.NextAfter, first.NewThrough, 12)
	sqltest.Require(t, err)
	if len(later.Posts) == 0 || later.Posts[0].ID != "seen-new" || len(later.NewPosts) != 1 || later.NewPosts[0].ID != "arriving" {
		t.Fatalf("frozen and arriving posts were mixed: %+v", later)
	}
	again, err := store.FeedReading(ctx, view.ID, 0, later.NewThrough, 1)
	sqltest.Require(t, err)
	if again.Posts[0].ID != "unseen-old" || len(again.NewPosts) != 0 {
		t.Fatalf("order changed during visit or new event repeated: %+v", again)
	}
	stored, err := store.MoveFeedInReading(ctx, view.ID, feeddata.ReadingMove{
		Mutation: feeddata.Mutation{ID: "first-move", ExpectedRevision: &again.OrderRevision},
		PostID:   "unseen-old", Position: 2,
	})
	sqltest.Require(t, err)
	if stored.Revision <= again.OrderRevision {
		t.Fatalf("manual reorder did not advance the revision: %+v", stored)
	}
	moved, err := store.FeedReading(ctx, view.ID, 0, later.NewThrough, 2)
	sqltest.Require(t, err)
	if moved.Posts[0].ID != "seen-new" || moved.Posts[1].ID != "unseen-old" {
		t.Fatalf("manual move did not update the active reading order: %+v", moved)
	}
}

func TestFeedSystemControlsKeepReadingAvailable(t *testing.T) {
	store, ctx := sqltest.Database(t)
	session, err := store.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	sqltest.Require(t, store.ConfigureFeedSystem(ctx, feeddata.SystemConfiguration{
		Policy: feeddata.ScheduleSystem, Anchor: "09:00", Controls: &feeddata.SystemControls{ProviderBusy: true},
	}))
	prefs, err := store.SetFeedBrief(ctx, "只看 Rust 编译器", "")
	sqltest.Require(t, err)
	schedule, err := store.FeedSchedule(ctx)
	sqltest.Require(t, err)
	next := time.Now().UTC().AddDate(0, 0, 1)
	morning := time.Date(next.Year(), next.Month(), next.Day(), 9, 0, 0, 0, time.UTC)
	candidate, err := schedule.NextCandidate(morning)
	sqltest.Require(t, err)
	if candidate == nil || candidate.Lane != feeddata.LaneEdition || !candidate.System {
		t.Fatalf("system edition phase: %+v", candidate)
	}
	// First consume the pending brief outside that day's scheduled event.
	sqltest.Require(t, store.TickFeedAt(ctx, []string{"fixture"}, time.Now))
	if work, err := store.Claim(ctx, "test-system-first", time.Minute); err == nil {
		sqltest.Require(t, store.Finish(ctx, work, "", "fixture completed"))
	} else {
		sqltest.Require(t, err)
	}
	sqltest.Require(t, store.TickFeedAt(ctx, []string{"fixture"}, func() time.Time { return candidate.OpensAt }))
	status, err := store.FeedStatus(ctx, true)
	sqltest.Require(t, err)
	if status.ActiveRun == nil || status.ActiveRun.PromptRevision == nil || *status.ActiveRun.PromptRevision != prefs.Revision ||
		status.LastScheduleSlot == nil || status.LastScheduleSlot.Lane != feeddata.LanePulse {
		t.Fatalf("provider overload did not substitute the system edition: %+v", status)
	}
	sqltest.Require(t, store.ConfigureFeedSystem(ctx, feeddata.SystemConfiguration{Controls: &feeddata.SystemControls{Disabled: true}}))
	if _, err := store.Claim(ctx, "paused", time.Minute); !errors.Is(err, job.ErrNoWork) {
		t.Fatalf("paused generation still claimed work: %v", err)
	}
	if _, err := store.SubmitFeedRun(ctx, feeddata.RunRequest{ID: "paused-manual", SessionID: session.ID, Instruction: "post", Model: "fixture"}); !errors.Is(err, feeddata.ErrGenerationPaused) {
		t.Fatalf("paused generation still admitted a manual post: %v", err)
	}
	snapshot, err := store.FeedSnapshot(ctx, nil, 8)
	sqltest.Require(t, err)
	batch, err := store.QueueFeedWire(ctx, feeddata.WireRequest{ID: "paused-wire"}, []string{"fixture"})
	sqltest.Require(t, err)
	if len(snapshot.Posts) == 0 || batch.Status != "finished" || batch.Reason != "source_unavailable" {
		t.Fatalf("paused read/Wire boundary wrong: %+v", batch)
	}
}

func TestFeedChatToolsUseSharedBackendAndForegroundOnly(t *testing.T) {
	store, ctx := sqltest.Database(t)
	session, err := store.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	registry := toolspkg.New(store, nil, nil, nil, nil, nil)
	work := workdata.Work{Submission: workdata.Submission{ID: "tool-work", SessionID: session.ID, Kind: "chat", Model: "fixture"}}
	call := func(name, id, args string) string {
		t.Helper()
		return sqltest.Invoke(registry, ctx, work, rttool.Call{ToolCall: llm.ToolCall{Arguments: args, ID: id, Name: name}})
	}
	set := call("feed.update_prompt", "prompt-set", `{"prompt":"Only cover the Rust compiler","revision":0}`)
	if !strings.Contains(set, "Only cover the Rust compiler") || set != call("feed.update_prompt", "prompt-set", `{"prompt":"Only cover the Rust compiler","revision":0}`) {
		t.Fatalf("tool did not preserve original brief receipt: %s", set)
	}
	if status := call("feed.get_status", "status", "{}"); !strings.Contains(status, "pendingBriefRevision") {
		t.Fatalf("status does not see tool write: %s", status)
	}
	if first := call("feed.regenerate", "regen", "{}"); !strings.Contains(first, `"state":"queued"`) {
		t.Fatalf("regeneration did not use the existing queue: %s", first)
	}
	for _, tool := range registry.Specs(t.Context(), workdata.Work{Submission: workdata.Submission{Kind: "chat", Scheduled: true}}) {
		if strings.HasPrefix(tool.Name, "feed.") {
			t.Fatalf("scheduled agent acquired Feed management tool %s", tool.Name)
		}
	}
}

func TestFeedStatusCountsVisiblePostsByScheduleDay(t *testing.T) {
	store, ctx := sqltest.Database(t)
	const zone = "Asia/Shanghai"
	_, err := store.SetUserTimeZone(ctx, zone, 0)
	sqltest.Require(t, err)
	_, err = store.Pool.ExecContext(ctx, `DELETE FROM feed_posts`)
	sqltest.Require(t, err)
	api := server.New(store, server.Config{})
	var empty struct{ Posts map[string]any }
	feedManagementCall(t, api, "GET", "/status", "", "", 200, &empty)
	if !reflect.DeepEqual(empty.Posts, map[string]any{"today": float64(0), "total": float64(0), "timeZone": zone}) {
		t.Fatalf("empty post stats: %+v", empty.Posts)
	}

	loc, err := time.LoadLocation(zone)
	sqltest.Require(t, err)
	y, m, d := time.Now().In(loc).Date()
	start := time.Date(y, m, d, 0, 0, 0, 0, loc)
	previous := start.Add(-time.Nanosecond)
	// Adjacent local days share a UTC date. The result must also exceed MaxPage.
	_, err = store.Pool.ExecContext(ctx, `WITH RECURSIVE n(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM n WHERE i<117)
		INSERT INTO feed_posts(post_id,origin,title,body,published_at)
		SELECT 'post-'||i,'generated','新闻','正文',?1 FROM n
		UNION ALL SELECT 'intro','intro','介绍','正文',?2
		UNION ALL SELECT 'tomorrow','generated','预告','正文',?3`,
		common.TimeBind(start), common.TimeBind(previous), common.TimeBind(start.AddDate(0, 0, 1)))
	sqltest.Require(t, err)
	sqltest.Require(t, store.DeleteFeedPost(ctx, "post-1", feeddata.Mutation{}))
	status, err := store.FeedStatus(ctx, false)
	sqltest.Require(t, err)
	if status.Posts.Total != 118 || status.Posts.Today != 116 {
		t.Fatalf("wrong day boundaries or tombstone count: %+v", status.Posts)
	}
	sqltest.Require(t, store.DeleteFeedPost(ctx, "tomorrow", feeddata.Mutation{}))
	var got feeddata.Status
	feedManagementCall(t, api, "GET", "/status", "", "", 200, &got)
	want := feeddata.PostStats{Total: 117, Today: 116, FirstDay: previous.Format(time.DateOnly), LastDay: start.Format(time.DateOnly), TimeZone: zone}
	if got.Posts != want {
		t.Fatalf("visible post stats: %+v, want %+v", got.Posts, want)
	}
}

func TestFeedChatToolsSummarizeListsAndSearchOnly(t *testing.T) {
	store, ctx := sqltest.Database(t)
	session, err := store.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	zone, err := store.SetUserTimeZone(ctx, "Asia/Shanghai", 0)
	sqltest.Require(t, err)
	_, err = store.Pool.ExecContext(ctx, `DELETE FROM feed_posts`)
	sqltest.Require(t, err)
	at := time.Date(2026, 12, 1, 16, 0, 0, 0, time.UTC)
	body := "  首行\n\t次行   " + strings.Repeat("界", 240) + "检索尾词"
	editorial := feeddata.Editorial{Kicker: "快讯", CoverID: strings.Repeat("a", 64),
		Sources: []feeddata.Source{{URL: "https://example.com/news", Title: "原文", VerifiedAt: at}}}
	add := func(id string, published time.Time) {
		t.Helper()
		_, err := store.Pool.ExecContext(ctx, `INSERT INTO feed_posts(post_id,origin,title,category,body,published_at,editorial_json,source_url,why,revision)
			VALUES(?1,'generated','新发布','技术',?2,?3,?4,?5,'选题理由',42)`,
			id, body, common.TimeBind(published), common.JsonBind(editorial), editorial.Sources[0].URL)
		sqltest.Require(t, err)
		_, err = store.Pool.ExecContext(ctx, `INSERT INTO feed_events(kind,post_id) VALUES('post_published',?1)`, id)
		sqltest.Require(t, err)
	}
	add("older", at.Add(-time.Minute))
	add("recent", at)
	registry := toolspkg.New(store, nil, nil, nil, nil, nil)
	work := workdata.Work{Submission: workdata.Submission{ID: "read-tools", SessionID: session.ID, Kind: "chat", Model: "fixture"}}
	call := func(name, args string, dst any) {
		t.Helper()
		raw := sqltest.Invoke(registry, ctx, work, rttool.Call{ToolCall: llm.ToolCall{Arguments: args, ID: recorderr.NewID(), Name: name}})
		sqltest.Require(t, json.Unmarshal([]byte(raw), dst))
	}
	var status feeddata.Status
	call("feed.get_status", "{}", &status)
	if status.Posts.Total != 2 || status.Posts.FirstDay != "2026-12-01" || status.Posts.LastDay != "2026-12-02" {
		t.Fatalf("tool status: %+v", status.Posts)
	}
	type page struct {
		Posts, NewPosts                                []map[string]any
		Revision, OrderRevision, NextAfter, NewThrough int64
		NextCursor                                     string
		View                                           feeddata.ReadingView
	}
	check := func(posts []map[string]any, id, day string) {
		t.Helper()
		want := map[string]any{"id": id, "localDay": day, "origin": "generated", "kicker": "快讯", "category": "技术",
			"title": "新发布", "postRevision": float64(42), "summary": "首行 次行 " + strings.Repeat("界", 73) + "…"}
		if len(posts) != 1 || !reflect.DeepEqual(posts[0], want) {
			t.Fatalf("expected one compact post: %+v", posts)
		}
	}
	api := server.New(store, server.Config{})
	var full feeddata.Snapshot
	feedManagementCall(t, api, "GET", "?limit=1", "", "", 200, &full)
	var list, next, search page
	call("feed.list_posts", `{"limit":1}`, &list)
	check(list.Posts, "recent", "2026-12-02")
	if list.NextCursor == "" || list.NextCursor != full.NextCursor || list.OrderRevision != full.OrderRevision || list.Revision != full.Revision {
		t.Fatalf("unexpected tool pagination: %+v", list)
	}
	call("feed.list_posts", fmt.Sprintf(`{"before":%q}`, list.NextCursor), &next)
	check(next.Posts, "older", "2026-12-01")
	call("feed.search", `{"query":"检索尾词","limit":1}`, &search)
	if !reflect.DeepEqual(search, list) {
		t.Fatalf("full-text search changed summary or pagination: %+v", search)
	}
	var detail feeddata.Post
	call("feed.get_post", `{"post_id":"recent"}`, &detail)
	if detail.Body != body || detail.ImageURL == "" || len(detail.Sources) != 1 || len(full.Posts) != 1 || !reflect.DeepEqual(detail, full.Posts[0]) {
		t.Fatal("detail tool or HTTP page lost full post content")
	}

	view := seedReadingView(t, store, "frozen", "recent", "older")
	_, err = store.SetUserTimeZone(ctx, "UTC", zone.Revision)
	sqltest.Require(t, err)
	add("arrival", at.Add(time.Minute))
	var reading, after page
	call("feed.list_posts", `{"view_id":"frozen","limit":1}`, &reading)
	check(reading.Posts, "recent", "2026-12-02")
	check(reading.NewPosts, "arrival", "2026-12-02")
	if reading.View != view || reading.NextAfter == 0 || reading.NewThrough <= view.Revision || reading.OrderRevision != reading.NewThrough {
		t.Fatalf("reading metadata: %+v", reading)
	}
	call("feed.list_posts", fmt.Sprintf(`{"view_id":"frozen","after":%d}`, reading.NextAfter), &after)
	check(after.Posts, "older", "2026-12-01")
}

func TestOrderedFeedImagesRequireVisiblePost(t *testing.T) {
	s, ctx := sqltest.Database(t)
	ids := []string{strings.Repeat("a", 64), strings.Repeat("b", 64), strings.Repeat("c", 64)}
	for i, id := range ids {
		_, err := s.Pool.ExecContext(ctx, `INSERT INTO feed_images(image_id,media_type,content) VALUES(?1,'image/png',?2)`, id, []byte{byte(i)})
		sqltest.Require(t, err)
	}
	ed := feeddata.Editorial{Kicker: "周末", CoverID: ids[0], ExtraImageIDs: ids[1:], Sources: []feeddata.Source{{URL: "https://example.com/news", Title: "原文", VerifiedAt: time.Now()}}}
	_, err := s.Pool.ExecContext(ctx, `INSERT INTO feed_posts(post_id,origin,title,category,body,published_at,editorial_json,source_url,why,revision) VALUES('pictures','generated','周末','生活','正文',?1,?2,?3,'选题理由',42)`, common.TimeBind(time.Now()), common.JsonBind(ed), ed.Sources[0].URL)
	sqltest.Require(t, err)
	post, err := s.FeedPost(ctx, "pictures")
	sqltest.Require(t, err)
	const cover = "/api/v1/feed/posts/pictures/image"
	if post.ImageURL != cover || !reflect.DeepEqual(post.ImageURLs, []string{cover, cover + "?index=1", cover + "?index=2"}) {
		t.Fatal(post.ImageURL, post.ImageURLs)
	}
	for i := range ids {
		img, err := s.FeedImage(ctx, "pictures", i)
		sqltest.Require(t, err)
		if len(img.Data) != 1 || img.Data[0] != byte(i) {
			t.Fatal("wrong order", i)
		}
	}
	if _, err := s.FeedImage(ctx, "pictures", 3); err == nil {
		t.Fatal("invalid index")
	}
	_, err = s.Pool.ExecContext(ctx, `DELETE FROM feed_posts WHERE post_id='pictures'`)
	sqltest.Require(t, err)
	if _, err := s.FeedImage(ctx, "pictures", 1); err == nil {
		t.Fatal("orphan image exposed")
	}
}
