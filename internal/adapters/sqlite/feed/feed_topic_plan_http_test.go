package feed_test

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	inference "github.com/dearsprout/sprout/internal/adapters/model"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	"github.com/dearsprout/sprout/internal/capabilities/sandbox/persona"
	webcap "github.com/dearsprout/sprout/internal/capabilities/web"
	"github.com/dearsprout/sprout/internal/features/feed"
	feeddata "github.com/dearsprout/sprout/internal/features/feed/contract"
	"github.com/dearsprout/sprout/internal/features/identity"
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	promptdata "github.com/dearsprout/sprout/internal/features/prompts/contract"
	publicwebcontract "github.com/dearsprout/sprout/internal/shared/publicweb"
	server "github.com/dearsprout/sprout/internal/transport/http"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestFeedTopicPlanWarmsAfterOpeningAndSaving(t *testing.T) {
	store, ctx := sqltest.Database(t)
	primary := sqltest.TaskMovePrimary(t, store)
	// Keep this brief-change test independent of the current edition window.
	// Scheduled coalescing is covered by TestFeedScheduleCoalescesPendingBriefWithDueEdition.
	sqltest.Require(t, store.ConfigureFeedSystem(ctx, feeddata.SystemConfiguration{
		Policy: feeddata.ScheduleSystem, Controls: &feeddata.SystemControls{EditionsPaused: true, ShortsPaused: true},
	}))
	history, err := store.Messages(ctx, primary.ID, 100)
	sqltest.Require(t, err)
	preferences, err := store.FeedPreferences(ctx)
	sqltest.Require(t, err)
	before, err := store.FeedSnapshot(ctx, nil, 50)
	sqltest.Require(t, err)
	documents := identity.NewDocuments(t.TempDir())
	savePublicInterest := func(subject string) feeddata.TopicPlan {
		t.Helper()
		memory, err := documents.ReadPersonaDocument(persona.MemoryDocument)
		sqltest.Require(t, err)
		memory, err = documents.SavePersonaDocument(persona.MemoryDocument,
			"仅供本地检验的私人记忆标记\n公开动态兴趣："+subject, memory.Version)
		sqltest.Require(t, err)
		return feed.ReviewTopicPlan(preferences.Prompt, memory.Markdown, true)
	}
	first := savePublicInterest("湿地鸟类迁徙")

	const model = "public-feed-fixture"
	const source = "https://proof.example/wetlands"
	const originalBody = "固定来源报告了候鸟回归湿地。"
	const searchLead = "仅用于定位原页的检索线索，不可替代正文。"
	page := publicwebcontract.Page{Version: 1, URL: source, FinalURL: source, RetrievedAt: time.Now().UTC(), Publication: &publicwebcontract.Publication{Value: time.Now().UTC().Format("2006-01-02"), Evidence: "fixture explicit publication metadata"}, Status: "success", Complete: true, Title: "湿地观测原始报告", MediaType: "text/plain", Paragraphs: []publicwebcontract.Paragraph{{Index: 1, Text: originalBody}}, ResponseBytes: len(originalBody), ResponseDigest: fmt.Sprintf("%x", sha256.Sum256([]byte(originalBody)))}
	page.Digest = proactivitydata.Digest(page)
	if !page.Valid() {
		t.Fatal("invalid original-page fixture")
	}
	var compositions, searches, drafts, reads atomic.Int32
	fixture := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Instructions string          `json:"instructions"`
			Input        json.RawMessage `json:"input"`
			Tools        json.RawMessage `json:"tools"`
		}
		if err := sqltest.DecodeModelFixture(r.Body, &request); err != nil || r.URL.Path != "/v1/responses" {
			t.Errorf("invalid model request: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		const privateMarker = "仅供本地检验的私人记忆标记"
		if strings.Contains(string(request.Input), privateMarker) {
			t.Error("private memory reached the provider fixture")
		}
		if string(request.Tools) == `[{"type":"browser.search"}]` {
			t.Error("retrieval incorrectly dispatched to model provider")
			w.WriteHeader(http.StatusBadRequest)
			return
		}

		if strings.Contains(request.Instructions, promptdata.Resolve(ctx, "feed/wire_desk")) {
			var history []struct {
				Type string `json:"type"`
			}
			_ = json.Unmarshal(request.Input, &history)
			n := 0
			for _, item := range history {
				if item.Type == "function_call" {
					n++
				}
			}
			name, args := "feed.finish_step", map[string]any{"output": map[string]any{}}
			if strings.Contains(string(request.Input), first.Questions[0].Subject) {
				switch n {
				case 0:
					name, args = "browser.search", map[string]any{"primary_query": map[string]any{"query": first.Questions[0].Subject + " 新观察", "language_code": "zh"}, "time_sensitivity": "recent_14d"}
				case 1:
					name, args = "browser.open", map[string]any{"url_id": source}
				case 2:
					drafts.Add(1)
					name, args = "feed.finalize_post", map[string]any{"post": map[string]any{"category": "生态", "title": "候鸟回归", "body_md": originalBody + " [来源](" + source + ")", "why_did_i_see_this": "湿地观察", "sources": []any{map[string]any{"url": source, "title": page.Title, "published_at": page.Publication.Value}}, "time_sensitivity": "recent_14d"}}
				}
			}
			raw, _ := json.Marshal(args)
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "completed", "output": []any{map[string]any{"type": "function_call", "call_id": fmt.Sprint("wire-", n), "name": name, "arguments": string(raw)}}})
			return
		}
		if !strings.Contains(request.Instructions, promptdata.Resolve(ctx, "feed/topic-composer")) {
			t.Errorf("unexpected inference %.80s", request.Instructions)
		}
		compositions.Add(1)
		content := `{"questions":[{"subject":1,"angle":"announcement"},{"subject":1,"angle":"evidence"},{"subject":1,"angle":"independent_reporting"}]}`
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, "data: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\",\"output\":[{\"type\":\"message\",\"content\":[{\"type\":\"output_text\",\"text\":%q}]}]}}\n\n", content)
	}))
	t.Cleanup(fixture.Close)
	transport := fixture.Client().Transport.(*http.Transport).Clone()
	transport.TLSClientConfig.ServerName = "127.0.0.1"
	transport.Proxy = nil
	transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		if address != "api.openai.com:443" {
			return nil, errors.New("provider fixture rejects unrelated destinations")
		}
		return (&net.Dialer{}).DialContext(ctx, network, fixture.Listener.Addr().String())
	}
	previousTransport := http.DefaultTransport
	http.DefaultTransport = transport
	t.Cleanup(func() { http.DefaultTransport = previousTransport; transport.CloseIdleConnections() })
	runtime := sqltest.NewRuntime(store, inference.Config{Endpoint: "https://api.openai.com/v1/responses", Model: model, APIKey: "fixture"},
		nil, documents, nil, nil)
	runtime.SetSearcher(webcap.SearchFunc(func(ctx context.Context, request webcap.Query) (webcap.Response, error) {
		searches.Add(1)
		if request.Query != first.Questions[0].Subject+" 新观察" {
			t.Error("search did not use the reviewed public topic")
		}
		return webcap.Response{Provider: "fixture", Query: request.Query, Results: []webcap.Result{{Title: "Original announcement", URL: source, Snippet: searchLead}}}, ctx.Err()
	}))
	runtime.SetPublicReader(func(readCtx context.Context, address string) (publicwebcontract.Page, error) {
		reads.Add(1)
		if err := readCtx.Err(); err != nil {
			return publicwebcontract.Page{}, err
		}
		if address != source {
			t.Errorf("unreviewed original URL: %s", address)
			return publicwebcontract.Page{}, errors.New("unexpected original fixture URL")
		}
		return page, nil
	})
	workerContext, stopWorker := context.WithCancel(ctx)
	workerDone := make(chan struct{})
	go func() { _ = runtime.Run(workerContext); close(workerDone) }()
	t.Cleanup(func() { stopWorker(); <-workerDone })
	models := []string{model}
	app := httptest.NewServer(server.New(store, server.Config{Models: models,
		FeedWire: feed.NewWire(models), FeedTopicPlan: runtime.Editorial().QueueFeedTopicPlan}))
	t.Cleanup(app.Close)
	call := func(method, path, body string) (int, []byte) {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, method, app.URL+"/api/v1/feed"+path, strings.NewReader(body))
		sqltest.Require(t, err)
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		res, err := app.Client().Do(req)
		sqltest.Require(t, err)
		defer res.Body.Close()
		data, err := io.ReadAll(res.Body)
		sqltest.Require(t, err)
		return res.StatusCode, data
	}
	coldBatch := func() (int, []byte) {
		t.Helper()
		status, data := call(http.MethodPost, "/wire/batches", `{"id":"before-plan"}`)
		if status != http.StatusAccepted && status != http.StatusOK {
			return status, data
		}
		return call(http.MethodGet, "/wire/batches/before-plan/stream", "")
	}
	planWorks := func() int {
		t.Helper()
		var n int
		sqltest.Require(t, store.Pool.QueryRowContext(ctx, `SELECT count(*) FROM work_items WHERE kind=?1`, feeddata.TopicPlanWorkKind).Scan(&n))
		return n
	}
	for _, path := range []string{"", "/status", "/preferences"} {
		if status, _ := call(http.MethodGet, path, ""); status != http.StatusOK {
			t.Fatalf("GET %s returned %d", path, status)
		}
	}
	if status, data := coldBatch(); status != http.StatusOK || !strings.Contains(string(data), `"reason":"quiet"`) || planWorks() != 0 {
		t.Fatalf("cold Wire request = %d %s", status, data)
	}
	for range 2 {
		if status, data := call(http.MethodPost, "/visit", ""); status != http.StatusOK || !strings.Contains(string(data), `"reason":"operator_paused"`) {
			t.Fatalf("visit = %d %s", status, data)
		}
	}
	if planWorks() != 1 {
		t.Fatalf("repeated visits queued %d plan jobs", planWorks())
	}
	assistant, err := store.AssistantStatus(ctx, primary.ID)
	sqltest.Require(t, err)
	if assistant.QueuedCount != 0 || assistant.RunningCount != 0 {
		t.Fatalf("planning leaked into the conversation status: %+v", assistant)
	}
	works, err := store.Work(ctx, primary.ID)
	sqltest.Require(t, err)
	if len(works) != 0 {
		t.Fatalf("planning leaked into the conversation work list: %+v", works)
	}
	waitForPlan := func(plan feeddata.TopicPlan, count int32) {
		t.Helper()
		deadline := time.Now().Add(8 * time.Second)
		for time.Now().Before(deadline) {
			questions, err := store.FeedTopicPlan(ctx, plan.Key)
			sqltest.Require(t, err)
			if plan.Approves(questions) && compositions.Load() == count {
				return
			}
			time.Sleep(25 * time.Millisecond)
		}
		t.Fatalf("plan did not become available after %d compositions (actual %d)", count, compositions.Load())
	}
	waitForPlan(first, 1)
	if status, data := coldBatch(); status != http.StatusOK || !strings.Contains(string(data), `"reason":"quiet"`) {
		t.Fatalf("settled empty batch was rewritten: %d %s", status, data)
	}
	if status, data := call(http.MethodPost, "/wire/batches", `{"id":"after-plan"}`); status != http.StatusAccepted {
		t.Fatal(status, string(data))
	}
	status, data := call(http.MethodGet, "/wire/batches/after-plan/stream", "")
	if status != http.StatusOK || !strings.Contains(string(data), source) || !strings.Contains(string(data), `"temporary":true`) || !strings.Contains(string(data), `"reason":"complete"`) {
		t.Fatalf("planned continuation = %d %s", status, data)
	}
	var emitted []feeddata.Post
	decoder := json.NewDecoder(strings.NewReader(string(data)))
	for {
		var frame feed.WireFrame
		if err := decoder.Decode(&frame); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			t.Fatal(err)
		}
		if frame.Unit != nil {
			emitted = append(emitted, *frame.Unit)
		}
	}
	if len(emitted) != 1 || emitted[0].ID == "" || emitted[0].Body != originalBody+" [来源]("+source+")" || emitted[0].SourceURL != source || !emitted[0].Temporary {
		t.Fatalf("missing actual original-derived temporary result: %+v", emitted)
	}
	stored, err := store.FeedWirePost(ctx, emitted[0].ID)
	sqltest.Require(t, err)
	if proactivitydata.Digest(stored) != proactivitydata.Digest(emitted[0]) {
		t.Fatal("temporary result differs from persisted receipt")
	}
	priorCounts := []int32{compositions.Load(), searches.Load(), drafts.Load(), reads.Load()}
	replayStatus, replayed := call(http.MethodGet, "/wire/batches/after-plan/stream", "")
	if replayStatus != http.StatusOK || !strings.HasSuffix(string(data), string(replayed)) {
		t.Fatalf("completed batch receipt was rewritten: %d %s", replayStatus, replayed)
	}
	afterCounts := []int32{compositions.Load(), searches.Load(), drafts.Load(), reads.Load()}
	for i, count := range priorCounts {
		if afterCounts[i] != count {
			t.Fatal("receipt replay reran research or models", priorCounts, afterCounts)
		}
	}
	second := savePublicInterest("红树林保护")
	body, err := json.Marshal(map[string]string{"prompt": preferences.Prompt})
	sqltest.Require(t, err)
	if status, _ := call(http.MethodPatch, "/preferences", string(body)); status != http.StatusOK {
		t.Fatalf("unchanged preference save returned %d", status)
	}
	waitForPlan(second, 2)
	if searches.Load() != 1 || drafts.Load() != 1 || reads.Load() != 1 || planWorks() != 2 {
		t.Fatalf("plans %d searches %d drafts %d reads %d", planWorks(), searches.Load(), drafts.Load(), reads.Load())
	}
	after, err := store.FeedSnapshot(ctx, nil, 50)
	sqltest.Require(t, err)
	runs, err := store.FeedRuns(ctx)
	sqltest.Require(t, err)
	later, err := store.Messages(ctx, primary.ID, 100)
	sqltest.Require(t, err)
	if len(runs) != 0 || before.Revision != after.Revision || len(before.Posts) != len(after.Posts) || len(history) != len(later) {
		t.Fatalf("planning affected ordinary Feed or chat: runs=%d revisions=%d/%d posts=%d/%d messages=%d/%d",
			len(runs), before.Revision, after.Revision, len(before.Posts), len(after.Posts), len(history), len(later))
	}
	assistant, err = store.AssistantStatus(ctx, primary.ID)
	sqltest.Require(t, err)
	works, err = store.Work(ctx, primary.ID)
	sqltest.Require(t, err)
	if assistant.QueuedCount != 0 || assistant.RunningCount != 0 || len(works) != 0 {
		t.Fatalf("topic/wire generation leaked into chat tasks: status=%+v work=%+v", assistant, works)
	}
	stopWorker()
	<-workerDone
	const changed = `{"prompt":"公开主题：海岸侵蚀"}`
	if status, _ := call(http.MethodPatch, "/preferences", changed); status != http.StatusOK {
		t.Fatalf("changed preference save returned %d", status)
	}
	if planWorks() != 2 {
		t.Fatal("an already-pending edition also queued a separate plan")
	}
	sqltest.Require(t, store.TickFeed(ctx, models))
	if status, _ := call(http.MethodPatch, "/preferences", changed); status != http.StatusOK {
		t.Fatalf("repeat preference save returned %d", status)
	}
	runs, err = store.FeedRuns(ctx)
	sqltest.Require(t, err)
	if planWorks() != 2 || len(runs) != 1 || runs[0].State != "queued" || runs[0].Trigger != feeddata.TriggerBriefChanged {
		t.Fatalf("expected one queued edition without a separate plan: %+v", runs)
	}
}
