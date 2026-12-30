package feed_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"testing"
	"time"

	sqlite "github.com/dearsprout/sprout/internal/adapters/sqlite"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	feeddata "github.com/dearsprout/sprout/internal/features/feed/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
)

func beginFeedWireFixture(t *testing.T, store *sqlite.Store, id string) workdata.Work {
	t.Helper()
	ctx := t.Context()
	_, err := store.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	batch, err := store.QueueFeedWire(ctx, feeddata.WireRequest{ID: id}, []string{"fixture"})
	sqltest.Require(t, err)
	if batch.Status != "queued" {
		t.Fatalf("batch not queued: %+v", batch)
	}
	work, err := store.Claim(ctx, "wire-fixture", time.Minute)
	sqltest.Require(t, err)
	return work
}

func appendFeedWireFixture(t *testing.T, store *sqlite.Store, work workdata.Work, id string, draft feeddata.Draft) feeddata.Post {
	t.Helper()
	digest := sha256.Sum256([]byte(draft.Body + draft.Title))
	if draft.SourceURL == "" {
		draft.SourceURL = "https://example.org/" + hex.EncodeToString(digest[:8])
	}
	sqltest.Require(t, store.AppendFeedWireJob(t.Context(), work, feeddata.WireDraft{Draft: draft, SourceKey: feeddata.WireSourceKey(draft.SourceURL), BodyDigest: hex.EncodeToString(digest[:])}))
	progress, err := store.FeedWireProgress(context.Background(), id, 0)
	sqltest.Require(t, err)
	return progress.Receipts[len(progress.Receipts)-1].Post
}

func TestFeedWireBoundsJournalWithoutRemovingPublishedPost(t *testing.T) {
	store, ctx := sqltest.Database(t)
	work := beginFeedWireFixture(t, store, "retained-wire")
	post := appendFeedWireFixture(t, store, work, "retained-wire", feeddata.Draft{Title: "Keep this post", Body: "Permanent result.", Why: "Save on share."})
	sqltest.Require(t, store.Finish(ctx, work, "complete", ""))
	_, err := store.ShareFeedPost(ctx, post.ID)
	sqltest.Require(t, err)
	_, err = store.Pool.ExecContext(ctx, `UPDATE feed_continuation_batches SET expires_at='2000-01-01 00:00:00.000000000+00:00' WHERE batch_id='retained-wire'`)
	sqltest.Require(t, err)
	_, err = store.QueueFeedWire(ctx, feeddata.WireRequest{ID: "new-wire"}, nil)
	sqltest.Require(t, err)
	saved, err := store.FeedPost(ctx, post.ID)
	sqltest.Require(t, err)
	if saved.ID != post.ID || saved.Temporary {
		t.Fatalf("materialized post changed: %+v", saved)
	}
	var receipts int
	sqltest.Require(t, store.Pool.QueryRowContext(ctx, `SELECT count(*) FROM feed_continuation_receipts WHERE post_id=?1`, post.ID).Scan(&receipts))
	if receipts != 0 {
		t.Fatal("expired receipt retained")
	}
}
