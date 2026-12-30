package feed_test

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	inference "github.com/dearsprout/sprout/internal/adapters/model"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	feeddata "github.com/dearsprout/sprout/internal/features/feed/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	server "github.com/dearsprout/sprout/internal/transport/http"
)

func fixtureRun(store interface {
	FeedRuns(context.Context) ([]feeddata.Run, error)
}, ctx context.Context, id string) (feeddata.Run, error) {
	runs, err := store.FeedRuns(ctx)
	if err != nil {
		return feeddata.Run{}, err
	}
	for _, run := range runs {
		if run.ID == id {
			return run, nil
		}
	}
	return feeddata.Run{}, recorderr.ErrNotFound
}

func TestFeedPublishesThroughChatAndStoresDiscussion(t *testing.T) {
	store, ctx := sqltest.Database(t)
	session, err := store.CreateSession(ctx, chatdata.SessionInput{Title: "Feed test"})
	sqltest.Require(t, err)
	other, err := store.CreateSession(ctx, chatdata.SessionInput{Title: "Separate Feed test session"})
	sqltest.Require(t, err)
	image, err := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+jP7sAAAAASUVORK5CYII=")
	sqltest.Require(t, err)
	digest, err := store.Files.Put("image/png", image)
	sqltest.Require(t, err)
	_, err = store.Pool.ExecContext(ctx, `INSERT INTO artifacts(session_id,artifact_id,path,media_type,content_bytes,content_sha256,thumbnail)
		VALUES (?1,'cover','cover.png','image/png',?2,lower(hex(?3)),?4)`, session.ID, len(image), digest, image)
	sqltest.Require(t, err)
	api := server.New(store, server.Config{Models: []string{"test-model"}})
	call := func(method, path, body string, status int, target any) {
		t.Helper()
		req := httptest.NewRequest(method, "http://localhost"+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		res := httptest.NewRecorder()
		api.ServeHTTP(res, req)
		if res.Code != status {
			t.Fatalf("%s %s status=%d, want %d: %s", method, path, res.Code, status, res.Body)
		}
		if target != nil {
			sqltest.Require(t, json.Unmarshal(res.Body.Bytes(), target))
		}
	}
	var snapshot feeddata.Snapshot
	call("GET", "/api/v1/feed?limit=1", "", 200, &snapshot)
	if len(snapshot.Posts) != 1 || snapshot.Posts[0].Origin != feeddata.OriginIntro || snapshot.Posts[0].Icon == "" || snapshot.NextCursor == "" {
		t.Fatalf("intro snapshot: %+v", snapshot)
	}
	intro := snapshot.Posts[0].ID
	var next feeddata.Snapshot
	call("GET", "/api/v1/feed?limit=1&cursor="+snapshot.NextCursor, "", 200, &next)
	if len(next.Posts) != 1 || next.Posts[0].ID == intro {
		t.Fatalf("cursor returned: %+v", next)
	}
	var post feeddata.Post
	call("PUT", "/api/v1/feed/posts/"+intro+"/reaction", `{"reaction":"like"}`, 200, &post)
	liked, err := store.FeedSnapshot(ctx, nil, 24)
	sqltest.Require(t, err)
	call("PUT", "/api/v1/feed/posts/"+intro+"/reaction", `{"reaction":"like"}`, 200, nil)
	call("GET", "/api/v1/feed/posts/"+intro, "", 200, &post)
	replayed, err := store.FeedSnapshot(ctx, nil, 24)
	sqltest.Require(t, err)
	if post.Reaction == nil || *post.Reaction != "like" || liked.Revision != replayed.Revision {
		t.Fatalf("reaction not durable or idempotent: %+v, %d → %d", post, liked.Revision, replayed.Revision)
	}
	call("PUT", "/api/v1/feed/posts/"+intro+"/reaction", `{}`, 400, nil)
	call("PUT", "/api/v1/feed/posts/"+intro+"/reaction", `{"reaction":null}`, 200, &post)
	if post.Reaction != nil {
		t.Fatalf("reaction did not clear: %+v", post)
	}
	var beforePrefs, afterPrefs feeddata.Preferences
	call("PATCH", "/api/v1/feed/preferences", `{"prompt":"A bias toward local history"}`, 200, &beforePrefs)
	call("PATCH", "/api/v1/feed/preferences", `{"prompt":"A bias toward local history"}`, 200, &afterPrefs)
	if beforePrefs != afterPrefs || beforePrefs.Prompt != "A bias toward local history" {
		t.Fatalf("preference no-op failed: %+v / %+v", beforePrefs, afterPrefs)
	}
	call("POST", "/api/v1/feed/runs", fmt.Sprintf(`{"sessionId":%q,"instruction":"Other image","imageArtifactId":"cover"}`, other.ID), 404, nil)

	feedDrafting := make(chan struct{}, 1)
	releaseDraft := make(chan struct{})
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []struct {
				Role    string            `json:"role"`
				Content string            `json:"content"`
				Calls   []json.RawMessage `json:"tool_calls"`
			} `json:"messages"`
			Tools []json.RawMessage `json:"tools"`
		}
		if err := sqltest.DecodeModelFixture(r.Body, &req); err != nil || len(req.Messages) == 0 {
			http.Error(w, "invalid inference request", 500)
			return
		}
		last := req.Messages[len(req.Messages)-1]
		w.Header().Set("Content-Type", "application/json")
		stageInput := last.Content
		calls := 0
		for _, m := range req.Messages[1:] {
			if m.Role == "user" && json.Valid([]byte(m.Content)) {
				stageInput = m.Content
				calls = 0
			}
			calls += len(m.Calls)
		}

		var stage struct {
			Stage string   `json:"stage"`
			Path  string   `json:"draft_file"`
			Icons []string `json:"feedIconNames"`
		}
		if json.Unmarshal([]byte(stageInput), &stage) == nil && stage.Stage != "" {
			if (stage.Stage == "commission" || stage.Stage == "research") != (stage.Path == "") {
				t.Errorf("unexpected draft path %q for %s", stage.Path, stage.Stage)
			}
			name, args := "feed.finish_step", map[string]any{"path": stage.Path}
			switch stage.Stage {
			case "commission":
				args = map[string]any{"output": map[string]any{"lookup": false}}
			case "research":
				args = map[string]any{"output": map[string]any{"notes": "Old staircase"}}
			case "draft":
				if strings.Contains(stageInput, "Settle as failed") {
					fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"bad draft"}}]}`)
					return
				}
				if calls == 0 {
					if len(stage.Icons) > 20 || !slices.Contains(stage.Icons, "microscope") {
						t.Errorf("bad icon shortlist %v", stage.Icons)
					}
					if !strings.Contains(stageInput, "local history") {
						t.Error("Feed drafting did not receive preference snapshot")
					}
					feedDrafting <- struct{}{}
					select {
					case <-releaseDraft:
					case <-r.Context().Done():
						return
					}
					name, args = "feed.write_file", map[string]any{"path": stage.Path, "content": `{"posts":[{"icon":"microscope","title":"A river's lost staircase","body_md":"The old steps still descend to the water.","why_did_i_see_this":"You asked for a short read about the riverside.","category":"History","sources":[{"url":"https://example.org/stairs","title":"Stairs","published_at":null}],"time_sensitivity":"recent_180d"}]}`}
				}
			}
			sendTool(w, fmt.Sprint(stage.Stage, calls), name, args)
			return
		}
		switch {

		case last.Role == "tool" && strings.HasPrefix(last.Content, "Loaded "):
			sendTool(w, "one-feed-post", "feed.create_post", map[string]string{"instruction": "Write about the old staircase", "source_url": "https://example.org/stairs", "image_artifact_id": "cover"})
		case last.Role == "tool":
			if !strings.Contains(last.Content, `"runId"`) {
				t.Errorf("feed tool receipt: %s", last.Content)
			}
			fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"Queued your Feed post."}}]}`)
		case strings.Contains(last.Content, "Referenced Feed post"):
			if !strings.Contains(last.Content, "The old steps still descend to the water.") {
				t.Error("discussion omitted the full published post")
			}
			fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"Those steps once served the ferry."}}]}`)
		case strings.Contains(last.Content, "Please publish a post about the riverside in my Feed."):
			sendTool(w, "load", "tool__load", map[string]any{"paths": []string{"feed"}})
		default:
			fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"Okay."}}]}`)
		}
	}))
	defer model.Close()
	workerCtx, cancel := context.WithCancel(ctx)
	workerDone := make(chan error, 1)
	worker := sqltest.NewRuntime(store, inference.Config{Endpoint: model.URL, Model: "test-model"}, nil, nil, nil, nil)
	go func() { workerDone <- worker.Run(workerCtx) }()
	defer func() {
		cancel()
		sqltest.Require(t, <-workerDone)
	}()

	messagePath := "/api/v1/sessions/" + session.ID + "/messages"
	chat := recorderr.NewID()
	call("POST", messagePath, fmt.Sprintf(`{"id":%q,"text":"Please publish a post about the riverside in my Feed."}`, chat), 202, nil)
	select {
	case <-feedDrafting:
	case <-time.After(6 * time.Second):
		t.Fatal("feed tool did not queue a model draft")
	}
	var runs []feeddata.Run
	call("GET", "/api/v1/feed/runs", "", 200, &runs)
	if len(runs) == 0 || runs[0].State != "running" || runs[0].PostID != "" {
		t.Fatalf("draft was exposed before publication: %+v", runs)
	}
	runID := runs[0].ID
	pending, err := store.FeedSnapshot(ctx, nil, 24)
	sqltest.Require(t, err)
	if len(pending.Posts) != len(liked.Posts) || slices.ContainsFunc(pending.Posts, func(post feeddata.Post) bool { return post.Origin != feeddata.OriginIntro }) {
		t.Fatalf("unexpected draft in feed: %+v", pending)
	}
	close(releaseDraft)
	waitRun := func(id, want string) feeddata.Run {
		t.Helper()
		deadline := time.Now().Add(6 * time.Second)
		for time.Now().Before(deadline) {
			run, err := fixtureRun(store, ctx, id)
			sqltest.Require(t, err)
			if run.State == want {
				return run
			}
			time.Sleep(25 * time.Millisecond)
		}
		t.Fatalf("run %s did not reach %s", id, want)
		return feeddata.Run{}
	}
	published := waitRun(runID, "ready")
	call("GET", "/api/v1/feed", "", 200, &snapshot)
	post = snapshot.Posts[0]
	if post.ID != published.PostID || post.Icon != "microscope" || post.Origin != feeddata.OriginGenerated || post.Why == "" || post.SourceURL != "https://example.org/stairs" || snapshot.Revision <= pending.Revision {
		t.Fatalf("published state did not project atomically: post=%+v run=%+v snapshot=%+v", post, published, snapshot)
	}
	if !strings.HasPrefix(post.ImageURL, "/api/v1/sessions/"+session.ID+"/artifacts/") {
		t.Fatalf("image is not a same-origin session artifact: %q", post.ImageURL)
	}
	mediaRequest := httptest.NewRequest("GET", "http://localhost"+post.ImageURL, nil)
	mediaResponse := httptest.NewRecorder()
	api.ServeHTTP(mediaResponse, mediaRequest)
	if mediaResponse.Code != 200 || mediaResponse.Header().Get("Content-Type") != "image/png" || mediaResponse.Body.String() != string(image) {
		t.Fatalf("image response status=%d type=%s", mediaResponse.Code, mediaResponse.Header().Get("Content-Type"))
	}

	call("POST", messagePath, `{"text":"missing post","feedPostId":"absent"}`, 404, nil)
	messageID := recorderr.NewID()
	body := fmt.Sprintf(`{"id":%q,"text":"What were those stairs used for?","feedPostId":%q}`, messageID, post.ID)
	call("POST", messagePath, body, 202, nil)
	call("POST", messagePath, body, 202, nil)
	call("POST", messagePath, strings.Replace(body, post.ID, intro, 1), 409, nil)

	var messages []chatdata.Message
	deadline := time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) {
		messages, err = store.Messages(ctx, session.ID, 20)
		sqltest.Require(t, err)
		if len(messages) == 4 {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if len(messages) != 4 || len(messages[2].Cards) != 1 || messages[2].Cards[0].ID != post.ID ||
		messages[2].Text != "What were those stairs used for?" || messages[3].Text != "Those steps once served the ferry." {
		t.Fatalf("unexpected conversation history: %+v", messages)
	}
	sessionEvents, err := store.Events(ctx, session.ID, 0, 100)
	sqltest.Require(t, err)
	var referenceEvents int
	for _, event := range sessionEvents {
		if event.Type == "message.created" && strings.Contains(string(event.Data), post.ID) {
			referenceEvents++
		}
	}
	call("GET", "/api/v1/feed/posts/"+post.ID, "", 200, &post)
	if referenceEvents != 1 || post.Discussions != 1 || post.Icon != "microscope" {
		t.Fatalf("reference was not idempotent: %d events / %d discussions", referenceEvents, post.Discussions)
	}

	streamServer := httptest.NewServer(api)
	defer streamServer.Close()
	streamCtx, stopStream := context.WithTimeout(ctx, 3*time.Second)
	defer stopStream()
	req, err := http.NewRequestWithContext(streamCtx, "GET", fmt.Sprintf("%s/api/v1/feed/events?afterSeq=%d", streamServer.URL, pending.Revision), nil)
	sqltest.Require(t, err)
	res, err := streamServer.Client().Do(req)
	sqltest.Require(t, err)
	defer res.Body.Close()
	reader := bufio.NewReader(res.Body)
	var stream strings.Builder
	for !strings.Contains(stream.String(), "post_published") {
		line, err := reader.ReadString('\n')
		sqltest.Require(t, err)
		stream.WriteString(line)
	}
	var event feeddata.Event
	for line := range strings.SplitSeq(stream.String(), "\n") {
		if data, ok := strings.CutPrefix(line, "data:"); ok && strings.Contains(data, "post_published") {
			sqltest.Require(t, json.Unmarshal([]byte(data), &event))
		}
	}
	if !strings.Contains(stream.String(), "event: feed.updated") || event.Post == nil || event.Post.ID != published.PostID || event.Post.Icon != "microscope" {
		t.Fatalf("unexpected feed stream: %s", stream.String())
	}
	failedID := recorderr.NewID()
	call("POST", "/api/v1/feed/runs", fmt.Sprintf(`{"id":%q,"sessionId":%q,"instruction":"Settle as failed"}`, failedID, session.ID), 202, nil)
	failed := waitRun(failedID, "failed")
	if failed.PostID != "" || failed.Error == "" || failed.TerminalReason != "model_error" {
		t.Fatalf("failed run is not truthful: %+v", failed)
	}
	call("POST", "/api/v1/feed/runs", fmt.Sprintf(`{"sessionId":%q,"instruction":"Reject unsafe source","sourceUrl":"javascript:alert(1)"}`, session.ID), 400, nil)
}

func TestFeedBackgroundAdmissionAndPublication(t *testing.T) {
	store, ctx := sqltest.Database(t)
	pauseFeedScheduleForTest(t, store, ctx)
	models := []string{"feed-test-model"}
	api := server.New(store, server.Config{Models: models})
	call := func(method, path, body, locale string, code int, target any) {
		t.Helper()
		req := httptest.NewRequest(method, "http://localhost/api/v1/feed"+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept-Language", locale)
		res := httptest.NewRecorder()
		api.ServeHTTP(res, req)
		if res.Code != code {
			t.Fatalf("%s %s: HTTP %d, want %d: %s", method, path, res.Code, code, res.Body)
		}
		sqltest.Require(t, json.Unmarshal(res.Body.Bytes(), target))
	}
	var old, saved, retry feeddata.Preferences
	call("PATCH", "/preferences", `{"prompt":"First brief"}`, "en-US", 200, &old)
	call("PATCH", "/preferences", `{"prompt":"Track library reopening dates"}`, "en;q=0.5, zh-CN", 200, &saved)
	call("PATCH", "/preferences", `{"prompt":" Track library reopening dates "}`, "en-GB", 200, &retry)
	if old.Revision >= saved.Revision || saved != retry {
		t.Fatalf("brief revisions: old=%+v saved=%+v retry=%+v", old, saved, retry)
	}
	sqltest.Require(t, store.TickFeed(ctx, nil))
	if _, err := store.PrimarySession(ctx); err == recorderr.ErrNotFound {
		sqltest.Require(t, store.TickFeed(ctx, models))
	}
	var pending feeddata.Status
	call("GET", "/status", "", "", 200, &pending)
	if pending.PendingBriefRevision == nil || *pending.PendingBriefRevision != saved.Revision || pending.RefreshInProgress {
		t.Fatalf("durable pending brief: %+v", pending)
	}
	var notAdmitted feeddata.Visit
	call("POST", "/visit", "", "", 200, &notAdmitted)
	if notAdmitted.Admitted || notAdmitted.Reason != "brief_pending" {
		t.Fatalf("visit while brief pending: %+v", notAdmitted)
	}

	primary := sqltest.TaskMovePrimary(t, store)
	before, err := store.Messages(ctx, primary.ID, 20)
	sqltest.Require(t, err)
	admissions := make(chan error, 6)
	for range cap(admissions) {
		go func() { admissions <- store.TickFeed(ctx, models) }()
	}
	for range cap(admissions) {
		sqltest.Require(t, <-admissions)
	}
	active, err := store.FeedStatus(ctx, true)
	sqltest.Require(t, err)
	if active.PendingBriefRevision != nil || !active.RefreshInProgress || active.ActiveRun == nil ||
		active.ActiveRun.Trigger != feeddata.TriggerBriefChanged || active.ActiveRun.SessionID != primary.ID ||
		active.ActiveRun.PromptRevision == nil || *active.ActiveRun.PromptRevision != saved.Revision {
		t.Fatalf("active brief: %+v", active)
	}
	var changedRuns int
	sqltest.Require(t, store.Pool.QueryRowContext(ctx, `SELECT count(*) FROM feed_runs WHERE trigger_kind='brief_changed'
		AND prompt_revision IN (?1,?2)`, old.Revision, saved.Revision).Scan(&changedRuns))
	if changedRuns != 1 {
		t.Fatalf("brief changes admitted %d runs", changedRuns)
	}
	work := sqltest.LeaseFeed(t, store, *active.ActiveRun)
	plan, err := store.FeedEditorialPlan(ctx, work)
	sqltest.Require(t, err)
	if plan.Prompt != saved.Prompt || plan.Locale != "zh-CN" || work.Model != models[0] {
		t.Fatalf("plan=%+v model=%q", plan, work.Model)
	}
	drafts := []feeddata.Draft{
		{Title: "Main library", Body: "Spring schedule posted.", Why: "You selected library dates.", Category: "Libraries", SourceURL: "https://example.org/library?track=hidden"},
		{Icon: "sun.png", Title: "Branch library", Body: "咖啡", Why: "You selected library dates.", Category: "Libraries", SourceURL: "https://example.org/branch"},
	}
	invalid := slices.Clone(drafts)
	invalid[1].SourceURL = "javascript:bad"
	bad, err := json.Marshal(feeddata.Publication{Drafts: invalid})
	sqltest.Require(t, err)
	if err := store.Finish(ctx, work, string(bad), ""); err == nil {
		t.Fatal("invalid second draft published an edition")
	}
	stillRunning, err := fixtureRun(store, ctx, work.ID)
	sqltest.Require(t, err)
	if stillRunning.State != "running" || len(stillRunning.PostIDs) != 0 {
		t.Fatalf("invalid publication did not roll back: %+v", stillRunning)
	}
	publication, err := json.Marshal(feeddata.Publication{Drafts: drafts})
	sqltest.Require(t, err)
	saveFeedPublicationFixture(t, store, work, drafts)
	sqltest.Require(t, store.Finish(ctx, work, string(publication), ""))
	ready, err := fixtureRun(store, ctx, work.ID)
	sqltest.Require(t, err)
	page, err := store.FeedSnapshot(ctx, nil, 2)
	sqltest.Require(t, err)
	if ready.State != "ready" || len(ready.PostIDs) != len(drafts) || ready.PostID != ready.PostIDs[0] ||
		page.Posts[0].ID != ready.PostIDs[0] || page.Posts[1].ID != ready.PostIDs[1] || page.Posts[1].Icon != "hot_beverage" || page.Posts[0].SourceURL != drafts[0].SourceURL {
		t.Fatalf("ready=%+v page=%+v", ready, page)
	}
	var oldPostID string
	var oldPostCount int
	sqltest.Require(t, store.Pool.QueryRowContext(ctx, `SELECT COALESCE(min(post_id),''),count(*) FROM feed_posts WHERE feed_work_id=?1`,
		ready.ID).Scan(&oldPostID, &oldPostCount))
	if oldPostID != ready.PostID || oldPostCount != 1 {
		t.Fatalf("old run reader sees %d posts, first %q", oldPostCount, oldPostID)
	}
	for _, reaction := range []feeddata.Reaction{"like", "dislike"} {
		_, err := store.SetFeedReaction(ctx, ready.PostID, &reaction)
		sqltest.Require(t, err)
	}
	call("POST", "/visit", "", "", 200, &notAdmitted)
	if notAdmitted.Admitted || notAdmitted.Reason != "recent_generation" {
		t.Fatalf("visit after recent generation: %+v", notAdmitted)
	}
	visitAt := func() time.Time { return time.Now().Add(2 * time.Hour) }
	visit, err := store.VisitFeedAt(ctx, models, "zh-CN", visitAt)
	sqltest.Require(t, err)
	if !visit.Admitted || visit.Run == nil || visit.Run.Trigger != feeddata.TriggerVisit {
		t.Fatalf("visit not admitted: %+v", visit)
	}
	visitWork := sqltest.LeaseFeed(t, store, *visit.Run)
	_, err = store.SetFeedReaction(ctx, ready.PostID, nil)
	sqltest.Require(t, err)
	visitPlan, err := store.FeedEditorialPlan(ctx, visitWork)
	sqltest.Require(t, err)
	if len(visitPlan.Coverage) < 2 || visitPlan.Coverage[0].SourceURL != "https://example.org/library" ||
		len(visitPlan.Feedback) == 0 || visitPlan.Feedback[0].Reaction == nil || *visitPlan.Feedback[0].Reaction != "dislike" {
		t.Fatalf("visit context was not frozen: %+v", visitPlan)
	}
	saveFeedPublicationFixture(t, store, visitWork, nil)
	sqltest.Require(t, store.Finish(ctx, visitWork, `{"drafts":[]}`, ""))
	empty, err := fixtureRun(store, ctx, visitWork.ID)
	sqltest.Require(t, err)
	if empty.State != "empty" || empty.PostID != "" || len(empty.PostIDs) != 0 {
		t.Fatalf("empty visit: %+v", empty)
	}
	duplicate, err := store.VisitFeedAt(ctx, models, "en-US", visitAt)
	sqltest.Require(t, err)
	if duplicate.Admitted || duplicate.Reason != "visit_slot_used" {
		t.Fatalf("duplicate visit: %+v", duplicate)
	}
	currentSchedule, err := store.FeedSchedule(ctx)
	sqltest.Require(t, err)
	due := time.Now().UTC().Add(15 * time.Minute).Truncate(time.Minute)
	t.Cleanup(func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		current, err := store.FeedSchedule(cleanup)
		sqltest.Require(t, err)
		currentSchedule.Revision = current.Revision
		_, err = store.SetFeedSchedule(cleanup, currentSchedule)
		sqltest.Require(t, err)
	})
	_, err = store.SetFeedSchedule(ctx, feeddata.Schedule{Enabled: true, Time: due.Format("15:04"), TimeZone: "UTC", Revision: currentSchedule.Revision})
	sqltest.Require(t, err)
	var scheduledStatus feeddata.Status
	call("GET", "/status", "", "", 200, &scheduledStatus)
	if scheduledStatus.NextScheduledAt == nil || !scheduledStatus.NextScheduledAt.Equal(due) || scheduledStatus.LatestRun == nil || scheduledStatus.LatestRun.ID != empty.ID {
		t.Fatalf("next schedule: %+v", scheduledStatus)
	}
	sqltest.Require(t, store.TickFeedAt(ctx, models, func() time.Time { return due }))
	sqltest.Require(t, store.TickFeedAt(ctx, models, func() time.Time { return due }))
	status, err := store.FeedStatus(ctx, true)
	sqltest.Require(t, err)
	if status.ActiveRun == nil || status.ActiveRun.Trigger != feeddata.TriggerScheduled || status.NextScheduledAt != nil {
		t.Fatalf("scheduled status: %+v", status)
	}
	scheduledWork := sqltest.LeaseFeed(t, store, *status.ActiveRun)
	scheduledPlan, err := store.FeedEditorialPlan(ctx, scheduledWork)
	sqltest.Require(t, err)
	for _, signal := range scheduledPlan.Feedback {
		if signal.Title == drafts[0].Title && signal.Reaction != nil {
			t.Fatalf("cleared reaction stayed in a later run: %+v", signal)
		}
	}
	saveFeedPublicationFixture(t, store, scheduledWork, nil)
	sqltest.Require(t, store.Finish(ctx, scheduledWork, `{"drafts":[]}`, ""))
	after, err := store.Messages(ctx, primary.ID, 20)
	sqltest.Require(t, err)
	if len(before) != len(after) {
		t.Fatalf("background feed changed chat history: %d -> %d", len(before), len(after))
	}
}

func TestFeedClaimLeavesRoomForChatAndRecoversExpiredLease(t *testing.T) {
	store, ctx := sqltest.Database(t)
	session, err := store.CreateSession(ctx, chatdata.SessionInput{Title: "Feed worker priority"})
	sqltest.Require(t, err)
	first, err := store.SubmitFeedRun(ctx, feeddata.RunRequest{SessionID: session.ID, Instruction: "First draft", Model: "local"})
	sqltest.Require(t, err)
	second, err := store.SubmitFeedRun(ctx, feeddata.RunRequest{SessionID: session.ID, Instruction: "Second draft", Model: "local"})
	sqltest.Require(t, err)
	chat, err := store.Submit(ctx, workdata.Submission{SessionID: session.ID, Kind: "chat", Text: "A foreground turn", Model: "local"})
	sqltest.Require(t, err)
	const raisedPriority = 10000
	_, err = store.Pool.ExecContext(ctx, `UPDATE work_items SET priority=?1 WHERE work_id IN (SELECT value FROM json_each(?2))`,
		raisedPriority, common.JsonArray([]string{first.ID, second.ID, chat.ID}))
	sqltest.Require(t, err)
	foreground, err := store.Claim(ctx, "foreground", time.Minute)
	sqltest.Require(t, err)
	if foreground.ID != chat.ID {
		t.Fatalf("equal priority claimed %q ahead of chat %q", foreground.ID, chat.ID)
	}
	sqltest.Require(t, store.Finish(ctx, foreground, "", ""))
	active, err := store.Claim(ctx, "first-feed", time.Minute)
	sqltest.Require(t, err)
	if active.ID != first.ID {
		t.Fatalf("first feed claim got %q, want %q", active.ID, first.ID)
	}
	chat, err = store.Submit(ctx, workdata.Submission{SessionID: session.ID, Kind: "chat", Text: "A lower priority turn", Model: "local"})
	sqltest.Require(t, err)
	_, err = store.Pool.ExecContext(ctx, `UPDATE work_items SET priority=?1 WHERE work_id=?2`, raisedPriority-1, chat.ID)
	sqltest.Require(t, err)
	foreground, err = store.Claim(ctx, "foreground", time.Minute)
	sqltest.Require(t, err)
	if foreground.ID != chat.ID {
		t.Fatalf("claimed %q while one feed lease was active, want chat %q", foreground.ID, chat.ID)
	}
	sqltest.Require(t, store.Finish(ctx, foreground, "", ""))
	_, err = store.Pool.ExecContext(ctx, `UPDATE work_executions SET lease_expires_at=(strftime('%Y-%m-%d %H:%M:%f', 'now', '-1 second') || '000000+00:00') WHERE work_id=?1`, first.ID)
	sqltest.Require(t, err)
	recovered, err := store.Claim(ctx, "recovered-feed", time.Minute)
	sqltest.Require(t, err)
	if recovered.ID != first.ID || recovered.Generation != active.Generation+1 {
		t.Fatalf("expired feed lease did not recover: %+v", recovered)
	}
	saveFeedPublicationFixture(t, store, recovered, nil)
	sqltest.Require(t, store.Finish(ctx, recovered, `{"drafts":[]}`, ""))
	following, err := store.Claim(ctx, "second-feed", time.Minute)
	sqltest.Require(t, err)
	if following.ID != second.ID {
		t.Fatalf("second feed claim got %q, want %q", following.ID, second.ID)
	}
	saveFeedPublicationFixture(t, store, following, nil)
	sqltest.Require(t, store.Finish(ctx, following, `{"drafts":[]}`, ""))
}

func TestFeedRejectsOneShotPublicationWithoutCurrentCheckpoint(t *testing.T) {
	store, ctx := sqltest.Database(t)
	session, err := store.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	run, err := store.SubmitFeedRun(ctx, feeddata.RunRequest{ID: "retired-one-shot", SessionID: session.ID, Model: "fixture", Instruction: "Write a post"})
	sqltest.Require(t, err)
	work := sqltest.LeaseFeed(t, store, run)
	if err := store.Finish(ctx, work, `{"title":"Old draft","body":"An unbound result.","why":"Old path."}`, ""); !errors.Is(err, recorderr.ErrInvalid) {
		t.Fatalf("unbound one-shot result accepted: %v", err)
	}
	saved, err := fixtureRun(store, ctx, work.ID)
	sqltest.Require(t, err)
	if len(saved.PostIDs) != 0 || saved.State != "running" {
		t.Fatalf("rejected result changed durable state: %+v", saved)
	}
	sqltest.Require(t, store.Finish(ctx, work, "", "unsupported execution contract"))
}
