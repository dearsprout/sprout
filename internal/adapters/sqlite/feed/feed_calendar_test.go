package feed_test

import (
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	feeddata "github.com/dearsprout/sprout/internal/features/feed/contract"
)

// The fall-back day in Los Angeles has 25 hours. A fixed UTC offset or a
// midnight+24h filter would silently move an adjacent day's publication slot.
func TestSQLiteFeedReadingMoveUsesLocalCalendarAcrossDST(t *testing.T) {
	store, ctx := sqltest.Database(t)
	_, err := store.Pool.ExecContext(ctx, `DELETE FROM feed_posts`)
	sqltest.Require(t, err)
	_, err = store.Pool.ExecContext(ctx, `UPDATE feed_schedule SET time_zone='America/Los_Angeles'`)
	sqltest.Require(t, err)
	add := func(id, stamp string) {
		t.Helper()
		at, e := time.Parse(time.RFC3339, stamp)
		sqltest.Require(t, e)
		_, e = store.Pool.ExecContext(ctx, `INSERT INTO feed_posts(post_id,origin,title,body,published_at) VALUES(?1,'generated',?1,'body',?2)`, id, common.TimeBind(at))
		sqltest.Require(t, e)
	}
	add("dst-early", "2026-11-01T07:30:00Z")
	add("dst-late", "2026-11-02T07:30:00Z")
	add("next-day", "2026-11-02T08:30:00Z")
	view := seedReadingView(t, store, "dst-reading", "next-day", "dst-late", "dst-early")
	page, err := store.FeedReading(ctx, view.ID, 0, 0, 20)
	sqltest.Require(t, err)
	if len(page.Posts) != 3 || page.Posts[0].Post.ID != "next-day" {
		t.Fatalf("initial order: %+v", page.Posts)
	}
	// Read the revision-bearing contract without assuming its field layout.
	move := feeddata.ReadingMove{}
	move.ID = "dst-move"
	move.PostID = "dst-early"
	move.Position = 1
	move.ExpectedRevision = &page.OrderRevision
	_, err = store.MoveFeedInReading(ctx, view.ID, move)
	sqltest.Require(t, err)
	page, err = store.FeedReading(ctx, view.ID, 0, 0, 20)
	sqltest.Require(t, err)
	want := []string{"next-day", "dst-early", "dst-late"}
	for i, id := range want {
		if page.Posts[i].Post.ID != id {
			t.Fatalf("crossed local-day boundary: %+v", page.Posts)
		}
	}
	if page.Posts[1].LocalDay != "2026-11-01" || page.Posts[2].LocalDay != "2026-11-01" {
		t.Fatalf("wrong local day: %+v", page.Posts)
	}
}
