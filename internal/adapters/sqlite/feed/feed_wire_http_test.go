package feed_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	"github.com/dearsprout/sprout/internal/features/feed"
	feeddata "github.com/dearsprout/sprout/internal/features/feed/contract"
	server "github.com/dearsprout/sprout/internal/transport/http"
)

func TestFeedWireStreamsAndMaterializesAcrossHTTPRestart(t *testing.T) {
	store, ctx := sqltest.Database(t)
	models := []string{"fixture"}
	_, err := store.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	_, err = store.QueueFeedWire(ctx, feeddata.WireRequest{ID: "wire-http-first", Locale: "zh-CN"}, models)
	sqltest.Require(t, err)
	work, err := store.Claim(ctx, "wire-http", time.Minute)
	sqltest.Require(t, err)
	appendFeedWireFixture(t, store, work, "wire-http-first", feeddata.Draft{Icon: "bell", Title: "第一篇滚动补文", Body: "固定来源一。", Why: "你想继续了解这个主题。", SourceURL: "https://example.org/first"})
	start := func(candidates []string) *httptest.Server {
		return httptest.NewServer(server.New(store, server.Config{
			Models: models, FeedWire: feed.NewWire(candidates),
		}))
	}
	app := start(models)
	defer app.Close()
	call := func(app *httptest.Server, method, path, body string) *http.Response {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, method, app.URL+path, strings.NewReader(body))
		sqltest.Require(t, err)
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		req.Header.Set("Accept-Language", "zh-CN")
		res, err := app.Client().Do(req)
		sqltest.Require(t, err)
		return res
	}
	decodePost := func(res *http.Response) feeddata.Post {
		t.Helper()
		defer res.Body.Close()
		if res.StatusCode != http.StatusOK {
			body, _ := io.ReadAll(res.Body)
			t.Fatalf("post request returned %d: %s", res.StatusCode, body)
		}
		var post feeddata.Post
		sqltest.Require(t, json.NewDecoder(res.Body).Decode(&post))
		return post
	}

	const batches = "/api/v1/feed/wire/batches"
	res := call(app, "GET", batches+"/wire-http-first/stream", "")
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK || res.Header.Get("Content-Type") != "application/x-ndjson" {
		t.Fatalf("wire response: %d, %v", res.StatusCode, res.Header)
	}
	frames := json.NewDecoder(res.Body)
	var state struct{ Status string }
	sqltest.Require(t, frames.Decode(&state))
	if state.Status != "running" {
		t.Fatal(state)
	}
	var first feed.WireFrame
	sqltest.Require(t, frames.Decode(&first))
	if first.Unit == nil || first.Unit.Icon != "bell" || !first.Unit.Temporary || first.Unit.ID != first.UnitKey || first.Done {
		t.Fatalf("first wire frame was not provisional: %+v", first)
	}
	busy := call(app, "POST", batches, `{"id":"wire-http-other"}`)
	var busyFrame feeddata.WireBatch
	sqltest.Require(t, json.NewDecoder(busy.Body).Decode(&busyFrame))
	busy.Body.Close()
	if busy.StatusCode != http.StatusOK || busyFrame.Status != "busy" {
		t.Fatalf("busy response: %d, %+v", busy.StatusCode, busyFrame)
	}
	firstPath := "/api/v1/feed/posts/" + first.UnitKey
	if detail := decodePost(call(app, "GET", firstPath, "")); !detail.Temporary || detail.Icon != "bell" || detail.ID != first.UnitKey {
		t.Fatalf("read did not keep item provisional: %+v", detail)
	}
	snapshot, err := store.FeedSnapshot(ctx, nil, 50)
	sqltest.Require(t, err)
	if slices.ContainsFunc(snapshot.Posts, func(post feeddata.Post) bool { return post.ID == first.UnitKey }) {
		t.Fatal("ordinary read materialized the streamed post")
	}
	appendFeedWireFixture(t, store, work, "wire-http-first", feeddata.Draft{Icon: "bell.png", Title: "咖啡", Body: "固定来源二。", Why: "这个角度之前没有出现。", SourceURL: "https://example.org/second"})
	sqltest.Require(t, store.Finish(ctx, work, "complete", ""))
	var second, done feed.WireFrame
	sqltest.Require(t, frames.Decode(&second))
	sqltest.Require(t, frames.Decode(&done))
	if second.Unit == nil || second.Unit.Icon != "hot_beverage" || second.UnitKey == first.UnitKey || !second.Unit.Temporary ||
		!done.Done || done.Units == nil || *done.Units != 2 {
		t.Fatalf("stream did not complete both units: %+v %+v", second, done)
	}
	res.Body.Close()
	app.Close()
	reopened := start(nil)
	defer reopened.Close()
	replay := call(reopened, "GET", batches+"/wire-http-first/stream", "")
	decoder := json.NewDecoder(replay.Body)
	var sameFirst, sameSecond, sameDone feed.WireFrame
	sqltest.Require(t, decoder.Decode(&sameFirst))
	sqltest.Require(t, decoder.Decode(&sameSecond))
	sqltest.Require(t, decoder.Decode(&sameDone))
	replay.Body.Close()
	if sameFirst.Unit == nil || sameFirst.Unit.Icon != "bell" || sameFirst.UnitKey != first.UnitKey || sameSecond.UnitKey != second.UnitKey || !sameDone.Done {
		t.Fatalf("replay regenerated or changed the receipt: %+v %+v %+v", sameFirst, sameSecond, sameDone)
	}
	withoutSource := call(reopened, "POST", batches, `{"id":"wire-unavailable"}`)
	var noSource feeddata.WireBatch
	sqltest.Require(t, json.NewDecoder(withoutSource.Body).Decode(&noSource))
	withoutSource.Body.Close()
	if noSource.Status != "finished" || noSource.Reason != "source_unavailable" || noSource.Units != 0 {
		t.Fatalf("disabled source admitted new work: %+v", noSource)
	}
	reaction := decodePost(call(reopened, "PUT", firstPath+"/reaction", `{"reaction":"like"}`))
	if reaction.Temporary || reaction.Icon != "bell" || reaction.ID != first.UnitKey || reaction.Reaction == nil || *reaction.Reaction != "like" {
		t.Fatalf("reaction did not materialize the first item: %+v", reaction)
	}
	edit := `{"id":"edit-icon","expectedRevision":` + strconv.FormatInt(reaction.PostRevision, 10) + `,"title":"航天","body":"阅读"}`
	for range 2 {
		edited := decodePost(call(reopened, "PATCH", firstPath, edit))
		if edited.Title != "航天" || edited.Icon != "bell" {
			t.Fatal("editing or replay reselected the icon", edited)
		}
	}
	if got := decodePost(call(reopened, "GET", firstPath, "")); got.Icon != "bell" {
		t.Fatal("detail recomputed the icon", got)
	}
	sharePath := "/api/v1/feed/posts/" + second.UnitKey + "/share"
	shared := decodePost(call(reopened, "POST", sharePath, ""))
	if shared.Temporary || shared.Icon != "hot_beverage" || shared.ID != second.UnitKey {
		t.Fatalf("share did not materialize the second item: %+v", shared)
	}
	_ = decodePost(call(reopened, "POST", sharePath, ""))
	var posts, shares int
	sqltest.Require(t, store.Pool.QueryRowContext(ctx, `SELECT count(*) FROM feed_posts WHERE post_id IN (?1,?2)`, first.UnitKey, second.UnitKey).Scan(&posts))
	sqltest.Require(t, store.Pool.QueryRowContext(ctx, `SELECT count(*) FROM feed_events WHERE kind='share_recorded' AND post_id=?1`, second.UnitKey).Scan(&shares))
	if posts != 2 || shares != 1 {
		t.Fatalf("materialization created %d posts and %d share events", posts, shares)
	}
}
