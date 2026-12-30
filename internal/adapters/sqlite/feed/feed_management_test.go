package feed_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	feedstore "github.com/dearsprout/sprout/internal/adapters/sqlite/feed"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	feeddata "github.com/dearsprout/sprout/internal/features/feed/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	server "github.com/dearsprout/sprout/internal/transport/http"
)

func feedManagementCall(t *testing.T, api http.Handler, method, path, body, locale string, status int, output any) {
	t.Helper()
	request := httptest.NewRequest(method, "http://localhost/api/v1/feed"+path, strings.NewReader(body))
	request.Header.Set("Accept-Language", locale)
	if body != "" {
		request.Header.Set("Content-Type", "application/json")
	}
	response := httptest.NewRecorder()
	api.ServeHTTP(response, request)
	if response.Code != status {
		t.Fatalf("%s %s status=%d want %d: %s", method, path, response.Code, status, response.Body)
	}
	if output != nil {
		sqltest.Require(t, json.Unmarshal(response.Body.Bytes(), output))
	}
}

func TestFeedManagementProjectsSpecificTasteAndWithdrawsDeletedDiscussion(t *testing.T) {
	store, ctx := sqltest.Database(t)
	_, err := store.Pool.ExecContext(ctx, `INSERT INTO feed_posts (post_id,origin,category,title,body)
		VALUES ('fixture','generated','History','One local museum','A single collection'),
		('neighbor','generated','History','An unrelated archive','Another collection')`)
	sqltest.Require(t, err)
	_, err = store.MarkFeedSeen(ctx, feeddata.SeenRequest{PostIDs: []string{"neighbor"}})
	sqltest.Require(t, err)
	currentFeedback := func() ([]feeddata.Feedback, int64) {
		t.Helper()
		var observations []feeddata.Feedback
		var revision int64
		sqltest.Require(t, store.Write(ctx, func(tx *common.Tx) error {
			var err error
			_, observations, revision, err = feedstore.SnapshotFeedInputs(ctx, tx, feeddata.TriggerRegenerate)
			return err
		}))
		return observations, revision
	}
	if items, _ := currentFeedback(); len(items) != 0 {
		t.Fatalf("reading projected unsupported taste: %+v", items)
	}
	for _, signal := range []struct {
		reaction feeddata.Reaction
		want     feeddata.Taste
	}{{"like", "positive"}, {"love", "strong_positive"}, {"dislike", "negative"}} {
		_, err := store.SetFeedReaction(ctx, "fixture", &signal.reaction)
		sqltest.Require(t, err)
		items, _ := currentFeedback()
		if len(items) != 1 || items[0].Title != "One local museum" || items[0].Taste != signal.want || items[0].ObservedAt == nil {
			t.Fatalf("signal %s changed the wrong taste: %+v", signal.reaction, items)
		}
	}
	session, err := store.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	_, err = store.Submit(ctx, workdata.Submission{ID: "feed-discussion", SessionID: session.ID, Kind: "chat", Model: "test-model",
		Text: "When was the museum collection published?", FeedPostID: "fixture"})
	sqltest.Require(t, err)
	_, err = store.SetFeedReaction(ctx, "fixture", nil)
	sqltest.Require(t, err)
	discussed, before := currentFeedback()
	if len(discussed) != 1 || discussed[0].Taste != "neutral" || !discussed[0].Discussion || discussed[0].Reaction != nil {
		t.Fatalf("clearing a reaction left a preference: %+v", discussed)
	}
	var messageID string
	sqltest.Require(t, store.Pool.QueryRowContext(ctx, `SELECT discussion_message_id FROM feed_events
		WHERE kind='discussion_recorded' AND post_id='fixture'`).Scan(&messageID))
	sqltest.Require(t, store.DeleteMessage(ctx, session.ID, messageID))
	sqltest.Require(t, store.DeleteMessage(ctx, session.ID, messageID))
	removed, after := currentFeedback()
	if len(removed) != 0 || after <= before {
		t.Fatalf("deleted discussion still contributed a preference: %v (%d -> %d)", removed, before, after)
	}
	events, err := store.FeedEvents(ctx, before)
	sqltest.Require(t, err)
	if len(events) != 1 || events[0].Kind != "discussion_withdrawn" || events[0].PostID != "fixture" {
		t.Fatalf("withdrawal receipt was absent or duplicated: %+v", events)
	}
}

func TestFeedManagementOrdersSearchesAndReplaysMutations(t *testing.T) {
	store, ctx := sqltest.Database(t)
	api := server.New(store, server.Config{})
	call := func(method, path, body string, status int, output any) {
		t.Helper()
		feedManagementCall(t, api, method, path, body, "", status, output)
	}
	var before feeddata.Snapshot
	call("GET", "?limit=1", "", 200, &before)
	if len(before.Posts) != 1 || before.NextCursor == "" {
		t.Fatalf("invalid first page: %+v", before)
	}
	oldFirst := before.Posts[0].ID
	var oldSecond feeddata.Snapshot
	call("GET", "?limit=1&cursor="+before.NextCursor, "", 200, &oldSecond)
	other := oldSecond.Posts[0].ID
	var order, retry feeddata.MutationResult
	reorder := fmt.Sprintf(`{"id":"move","postIds":[%q,%q],"expectedRevision":%d}`, other, oldFirst, before.OrderRevision)
	call("PUT", "/order", reorder, 200, &order)
	call("PUT", "/order", reorder, 200, &retry)
	if order.Revision <= before.OrderRevision || order != retry {
		t.Fatalf("order revisions: cursor=%d order=%+v retry=%+v", before.OrderRevision, order, retry)
	}
	call("PUT", "/order", fmt.Sprintf(`{"id":"move","postIds":[%q,%q],"expectedRevision":%d}`, oldFirst, other, before.OrderRevision), 409, nil)
	call("PUT", "/order", fmt.Sprintf(`{"id":"move-stale","postIds":[%q,%q],"expectedRevision":%d}`, oldFirst, other, before.OrderRevision), 409, nil)
	call("GET", "?cursor="+before.NextCursor, "", 409, nil)
	var first, second feeddata.Snapshot
	call("GET", "?limit=1", "", 200, &first)
	call("GET", "?limit=1&cursor="+first.NextCursor, "", 200, &second)
	if first.Posts[0].ID != other || second.Posts[0].ID != oldFirst || !first.Posts[0].PublishedAt.Equal(oldSecond.Posts[0].PublishedAt) {
		t.Fatalf("reorder moved publication times or page boundary: %+v %+v", first, second)
	}
	var one feeddata.Post
	call("PATCH", "/posts/"+other, `{"id":"edit","expectedRevision":0,"title":"百分号 % 文本","body":"Only a literal percent here."}`, 200, &one)
	call("PATCH", "/posts/"+other, `{"id":"edit-stale","expectedRevision":0,"title":"Ignored"}`, 409, nil)
	call("PATCH", "/posts/"+other, `{"id":"edit","expectedRevision":0,"title":"Ignored"}`, 409, nil)
	var found feeddata.Snapshot
	call("GET", "/search?q="+url.QueryEscape("%"), "", 200, &found)
	if one.Title != "百分号 % 文本" || one.PostRevision == 0 || len(found.Posts) != 1 || found.Posts[0].ID != other {
		t.Fatalf("edit/search result: %+v / %+v", one, found)
	}
	call("GET", "/search?q=", "", 400, nil)
	var seen feeddata.MutationResult
	call("POST", "/posts/seen", fmt.Sprintf(`{"id":"failed-batch","postIds":[%q,"absent"]}`, oldFirst), 404, nil)
	call("GET", "/posts/"+oldFirst, "", 200, &one)
	if one.SeenAt != nil {
		t.Fatalf("invalid batch partially changed another post: %+v", one)
	}
	call("POST", "/posts/"+other+"/seen", `{"id":"seen"}`, 200, &seen)
	call("POST", "/posts/"+other+"/seen", `{"id":"seen"}`, 200, &retry)
	if seen != retry {
		t.Fatalf("seen replay: %+v / %+v", seen, retry)
	}
	call("GET", "/posts/"+other, "", 200, &one)
	if one.SeenAt == nil {
		t.Fatalf("seen timestamp absent: %+v", one)
	}
	call("DELETE", "/posts/"+other, fmt.Sprintf(`{"id":"delete","expectedRevision":%d}`, one.PostRevision), 204, nil)
	call("DELETE", "/posts/"+other, fmt.Sprintf(`{"id":"delete","expectedRevision":%d}`, one.PostRevision), 204, nil)
	call("GET", "/posts/"+other, "", 404, nil)
	call("PUT", "/posts/"+other+"/reaction", `{"reaction":"love"}`, 404, nil)
	call("GET", "/search?q="+url.QueryEscape("%"), "", 200, &found)
	if len(found.Posts) != 0 {
		t.Fatalf("deleted post still in search: %+v", found)
	}
	var retained bool
	sqltest.Require(t, store.Pool.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM feed_posts WHERE post_id=?1)`, other).Scan(&retained))
	if !retained {
		t.Fatal("post identity and historical references were discarded")
	}
	events, err := store.FeedEvents(ctx, before.Revision)
	sqltest.Require(t, err)
	kinds := make([]string, 0, len(events))
	for _, event := range events {
		if event.Post != nil {
			t.Fatal("replay exposed a deleted post")
		}
		kinds = append(kinds, event.Kind)
	}
	if !slices.Equal(kinds, []string{"order_changed", "post_changed", "post_seen", "post_deleted"}) {
		t.Fatalf("unexpected changes or duplicate replay events: %v", kinds)
	}
}

func TestFeedManagementWireSeenDeletionAndReactionHistory(t *testing.T) {
	store, ctx := sqltest.Database(t)
	work := beginFeedWireFixture(t, store, "temporary")
	draft := feeddata.Draft{Title: "Live bulletin", Body: "Public notice fact.", Why: "Current reader topic"}
	wire := appendFeedWireFixture(t, store, work, "temporary", draft)
	draft.Title = "Second bulletin"
	other := appendFeedWireFixture(t, store, work, "temporary", draft)
	sqltest.Require(t, store.Finish(ctx, work, "complete", ""))
	api := server.New(store, server.Config{})
	call := func(method, path, body string, status int, output any) {
		t.Helper()
		feedManagementCall(t, api, method, path, body, "", status, output)
	}
	var current feeddata.Post
	call("POST", "/posts/"+wire.ID+"/seen", "", 200, nil)
	call("GET", "/posts/"+wire.ID, "", 200, &current)
	if !current.Temporary || current.SeenAt == nil {
		t.Fatalf("seeing did not preserve the temporary identity: %+v", current)
	}
	call("PUT", "/posts/"+wire.ID+"/reaction", `{"reaction":null}`, 200, &current)
	if !current.Temporary {
		t.Fatalf("clearing a temporary reaction materialized %+v", current)
	}
	call("DELETE", "/posts/"+wire.ID, "", 204, nil)
	call("DELETE", "/posts/"+wire.ID, "", 204, nil)
	call("GET", "/posts/"+wire.ID, "", 404, nil)
	call("POST", "/posts/"+wire.ID+"/share", "", 404, nil)
	call("PUT", "/posts/"+wire.ID+"/reaction", `{"reaction":"love"}`, 404, nil)
	current = feeddata.Post{}
	call("PUT", "/posts/"+other.ID+"/reaction", `{"id":"love-first","reaction":"love"}`, 200, &current)
	if current.Temporary || current.Reaction == nil || *current.Reaction != "love" || current.ID != other.ID {
		t.Fatalf("invalid initial materialized reaction: %+v", current)
	}
	loveRevision := current.PostRevision
	call("PUT", "/posts/"+other.ID+"/reaction", `{"reaction":"dislike"}`, 200, &current)
	call("PUT", "/posts/"+other.ID+"/reaction", `{"id":"love-first","reaction":"love"}`, 200, &current)
	if current.PostRevision != loveRevision || current.Reaction == nil || *current.Reaction != "love" {
		t.Fatalf("operation retry did not replay the earlier receipt: %+v", current)
	}
	call("GET", "/posts/"+other.ID, "", 200, &current)
	if current.Reaction == nil || *current.Reaction != "dislike" {
		t.Fatalf("retry overwrote the newer reaction: %+v", current)
	}
	call("PUT", "/posts/"+other.ID+"/reaction", `{"reaction":null}`, 200, &current)
	call("PATCH", "/posts/"+other.ID, fmt.Sprintf(`{"id":"patch-bulletin","expectedRevision":%d,"title":"Edited bulletin"}`, current.PostRevision), 200, &current)
	settled, err := store.FeedWireProgress(ctx, "temporary", 0)
	sqltest.Require(t, err)
	if len(settled.Receipts) != 1 || settled.Receipts[0].Post.ID != other.ID || settled.Receipts[0].Post.Title != current.Title || settled.Receipts[0].Post.PostRevision != current.PostRevision {
		t.Fatalf("Wire replay resurrected deleted or stale content: %+v", settled)
	}
	events, err := store.FeedEvents(ctx, 0)
	sqltest.Require(t, err)
	var reactions []feeddata.Event
	for _, event := range events {
		if event.Kind == "reaction_changed" && event.PostID == other.ID {
			reactions = append(reactions, event)
		}
	}
	if len(reactions) != 3 || reactions[0].PreviousReaction != nil || *reactions[0].Reaction != "love" ||
		*reactions[1].PreviousReaction != "love" || *reactions[1].Reaction != "dislike" ||
		*reactions[2].PreviousReaction != "dislike" || reactions[2].Reaction != nil {
		t.Fatalf("reaction history: %+v", reactions)
	}
}

func TestFeedManagementObservesVisitsAndCoalescesRegeneration(t *testing.T) {
	store, ctx := sqltest.Database(t)
	api := server.New(store, server.Config{Models: []string{"test-model"}})
	call := func(method, path, body, locale string, status int, output any) {
		t.Helper()
		feedManagementCall(t, api, method, path, body, locale, status, output)
	}
	call("GET", "", "", "", 200, nil)
	call("GET", "/status", "", "", 200, nil)
	var count int
	sqltest.Require(t, store.Pool.QueryRowContext(ctx, `SELECT count(*) FROM feed_visits`).Scan(&count))
	if count != 0 {
		t.Fatalf("ordinary reads recorded %d visits", count)
	}
	var first, repeat feeddata.Visit
	call("POST", "/visit", `{"id":"open"}`, "zh-CN", 200, &first)
	call("POST", "/visit", `{"id":"open"}`, "zh-CN", 200, &repeat)
	call("POST", "/visit", `{"id":"open"}`, "en-US", 409, nil)
	sqltest.Require(t, store.Pool.QueryRowContext(ctx, `SELECT count(*) FROM feed_visits`).Scan(&count))
	if count != 1 || first.Reason != "scheduled_soon" || first != repeat {
		t.Fatalf("visit observation and replay: count=%d first=%+v repeat=%+v", count, first, repeat)
	}
	_, err := store.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	call("PATCH", "/preferences", `{"prompt":"Track one local museum"}`, "zh-CN", 200, nil)
	var original, coalesced, newer feeddata.Run
	call("POST", "/regenerate", `{"id":"regen-one"}`, "zh-CN", 202, &original)
	call("POST", "/regenerate", `{"operationId":"regen-two"}`, "zh-CN", 202, &coalesced)
	if original.ID == "" || original.ID != coalesced.ID || original.Trigger != feeddata.TriggerRegenerate {
		t.Fatalf("in-flight regenerate not coalesced: %+v / %+v", original, coalesced)
	}
	call("PATCH", "/preferences", `{"prompt":"Track a different archive"}`, "zh-CN", 200, nil)
	call("POST", "/regenerate", `{"id":"regen-three"}`, "zh-CN", 202, &newer)
	call("POST", "/regenerate", `{"id":"regen-one"}`, "en-US", 409, nil)
	replayed, err := store.RegenerateFeed(ctx, "regen-one", nil, "zh-CN")
	sqltest.Require(t, err)
	if newer.ID == original.ID || replayed.ID != original.ID || *newer.PromptRevision <= *original.PromptRevision {
		t.Fatalf("regenerate did not freeze brief or survive changed capabilities: %+v / %+v / %+v", original, newer, replayed)
	}
	status, err := store.FeedStatus(ctx, true)
	sqltest.Require(t, err)
	if status.PendingBriefRevision != nil {
		t.Fatalf("regenerate left the same brief pending again: %+v", status)
	}
}
