package feed_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	sqlite "github.com/dearsprout/sprout/internal/adapters/sqlite"
	"github.com/dearsprout/sprout/internal/bootstrap/policies"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	"github.com/dearsprout/sprout/internal/features/feed"
	feeddata "github.com/dearsprout/sprout/internal/features/feed/contract"
	runtimejob "github.com/dearsprout/sprout/internal/runtime/job"
	server "github.com/dearsprout/sprout/internal/transport/http"
)

func TestFeedDurableWireResumesAfterDisconnectAndLeaseTransfer(t *testing.T) {
	store, ctx := sqltest.Database(t)
	session, err := store.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	models := []string{"fixture"}
	wire := feed.NewWire(models)
	app := httptest.NewServer(server.New(store, server.Config{Models: models, FeedWire: wire}))
	defer app.Close()
	call := func(method, path, body string) *http.Response {
		t.Helper()
		request, err := http.NewRequestWithContext(ctx, method, app.URL+path, strings.NewReader(body))
		sqltest.Require(t, err)
		request.Header.Set("Accept-Language", "zh-CN")
		if body != "" {
			request.Header.Set("Content-Type", "application/json")
		}
		result, err := app.Client().Do(request)
		sqltest.Require(t, err)
		return result
	}
	const collection = "/api/v1/feed/wire/batches"
	const path = collection + "/durable-wire"
	queued := call("POST", collection, `{"id":"durable-wire"}`)
	queued.Body.Close()
	if queued.StatusCode != http.StatusAccepted {
		t.Fatalf("queue status %d", queued.StatusCode)
	}
	var initial struct {
		Status string `json:"status"`
	}
	stream := call("GET", path+"/stream", "")
	sqltest.Require(t, json.NewDecoder(stream.Body).Decode(&initial))
	stream.Body.Close()
	if initial.Status != "queued" {
		t.Fatalf("opening frame %+v", initial)
	}
	visibleWork, err := store.Work(ctx, session.ID)
	sqltest.Require(t, err)
	if len(visibleWork) != 0 {
		t.Fatalf("wire job appeared in main chat: %+v", visibleWork)
	}
	old, err := store.Claim(ctx, "wire-owner-a", time.Minute)
	sqltest.Require(t, err)
	if old.Kind != feeddata.WireWorkKind {
		t.Fatalf("wrong work claimed %+v", old)
	}
	job, err := store.FeedWireJob(ctx, old)
	sqltest.Require(t, err)
	if budget := time.Until(job.Deadline); budget < 4*time.Minute || budget > feeddata.WireRunBudget {
		t.Fatalf("unexpected run budget %v", budget)
	}
	draft := func(title, bodyDigest string) feeddata.WireDraft {
		digest := sha256.Sum256([]byte(bodyDigest))
		page := "https://example.org/release-notes"
		return feeddata.WireDraft{
			Draft:     feeddata.Draft{Title: title, Body: bodyDigest, Why: "This release affects the selected subject.", SourceURL: page},
			SourceKey: page, BodyDigest: hex.EncodeToString(digest[:]),
		}
	}
	first := draft("First release", "An original release added feature A.")
	sqltest.Require(t, store.AppendFeedWireJob(ctx, old, first))
	saved, err := store.FeedWireProgress(ctx, "durable-wire", 0)
	sqltest.Require(t, err)
	if saved.Units != 1 || len(saved.Receipts) != 1 || saved.Receipts[0].Seq != 1 {
		t.Fatalf("no durable first receipt %+v", saved)
	}
	// Simulate process loss without delaying or changing the frozen batch deadline.
	_, err = store.Pool.ExecContext(ctx, `UPDATE work_executions SET lease_expires_at=(strftime('%Y-%m-%d %H:%M:%f', 'now', '-1 second') || '000000+00:00') WHERE work_id=?1`, old.ID)
	sqltest.Require(t, err)
	reopened, err := sqlite.Open(ctx, os.Getenv("SPROUT_TEST_DATABASE_PATH"), policies.New())
	sqltest.Require(t, err)
	defer reopened.Close()
	reclaimed, err := reopened.Claim(ctx, "wire-owner-b", time.Minute)
	sqltest.Require(t, err)
	restarted, err := reopened.FeedWireJob(ctx, reclaimed)
	sqltest.Require(t, err)
	if reclaimed.ID != old.ID || reclaimed.Generation <= old.Generation || !restarted.Deadline.Equal(job.Deadline) ||
		restarted.Units != 1 || len(restarted.Plan.PriorBodies[first.SourceKey]) != 1 {
		t.Fatalf("reclaim changed receipt or deadline: %+v %+v", reclaimed, restarted)
	}
	if err := store.AppendFeedWireJob(ctx, old, first); !errors.Is(err, runtimejob.ErrLease) {
		t.Fatalf("old worker wrote after lease transfer: %v", err)
	}
	rephrased := first
	rephrased.Draft.Title = "Renamed first release"
	sqltest.Require(t, reopened.AppendFeedWireJob(ctx, reclaimed, rephrased))
	sqltest.Require(t, reopened.AppendFeedWireJob(ctx, reclaimed, draft("Second release", "A later update resolves a different issue B.")))
	sqltest.Require(t, reopened.Finish(ctx, reclaimed, "complete", ""))
	replay := call("GET", path+"/stream?afterSeq=1", "")
	defer replay.Body.Close()
	decoder := json.NewDecoder(replay.Body)
	var second, done struct {
		feed.WireFrame
		Seq int `json:"seq"`
	}
	sqltest.Require(t, decoder.Decode(&second))
	sqltest.Require(t, decoder.Decode(&done))
	if second.Seq != 2 || second.Unit == nil || second.Unit.Title != "Second release" || !done.Done ||
		done.Units == nil || *done.Units != 2 || done.Reason != "complete" {
		t.Fatalf("resume frames %+v %+v", second, done)
	}
	liked := feeddata.Reaction("love")
	materialized, err := store.SetFeedReaction(ctx, saved.Receipts[0].Post.ID, &liked)
	sqltest.Require(t, err)
	if materialized.ID != saved.Receipts[0].Post.ID || materialized.Temporary {
		t.Fatalf("materialization changed identity %+v", materialized)
	}
}

func TestFeedDurableWireQueueExpiry(t *testing.T) {
	store, ctx := sqltest.Database(t)
	_, err := store.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	models := []string{"fixture"}
	request := feeddata.WireRequest{ID: "expired-wire", Locale: "en"}
	batch, err := store.QueueFeedWire(ctx, request, models)
	sqltest.Require(t, err)
	if batch.Status != "queued" {
		t.Fatalf("unexpected start state %+v", batch)
	}
	_, err = store.Pool.ExecContext(ctx, `UPDATE feed_continuation_batches SET lease_expires_at=(strftime('%Y-%m-%d %H:%M:%f', 'now', '-1 second') || '000000+00:00') WHERE batch_id=?1`, batch.ID)
	sqltest.Require(t, err)
	if _, err := store.Claim(ctx, "wire-owner", time.Minute); !errors.Is(err, runtimejob.ErrNoWork) {
		t.Fatalf("expired batch was claimed: %v", err)
	}
	expired, err := store.FeedWireProgress(ctx, batch.ID, 0)
	sqltest.Require(t, err)
	if expired.Status != "finished" || expired.Reason != "interrupted" {
		t.Fatalf("queue deadline did not commit %+v", expired)
	}

}

func TestFeedDurableWireUnavailableAdmissionIsReplayable(t *testing.T) {
	store, ctx := sqltest.Database(t)
	_, err := store.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	request := feeddata.WireRequest{ID: "unavailable-retained", Locale: "en"}
	initial, err := store.QueueFeedWire(ctx, request, nil)
	sqltest.Require(t, err)
	replay, err := store.QueueFeedWire(ctx, request, []string{"fixture"})
	sqltest.Require(t, err)
	if initial != replay || replay.Status != "finished" || replay.Reason != "source_unavailable" {
		t.Fatalf("availability changed the accepted batch: initial=%+v replay=%+v", initial, replay)
	}
	progress, err := store.FeedWireProgress(ctx, request.ID, 0)
	sqltest.Require(t, err)
	if progress.WireBatch != replay || len(progress.Receipts) != 0 {
		t.Fatalf("unavailable result not replayed: %+v", progress)
	}

}
