package web_test

import (
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	"github.com/dearsprout/sprout/internal/capabilities/web"
	"github.com/dearsprout/sprout/internal/shared/publicweb"
	"sync"
	"testing"
	"time"
)

func TestWebStorage(t *testing.T) {
	s, ctx := sqltest.Database(t)
	room, e := s.EnsurePrimarySession(ctx)
	sqltest.Require(t, e)
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if err := s.UpdateState(ctx, "test", func(v *web.State) { v.Used++; v.Failures++ }); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	sqltest.Require(t, s.UpdateState(ctx, "test", func(v *web.State) {
		if v.Used != 8 || v.Failures != 8 {
			t.Error(v)
		}
	}))
	now := time.Now()
	sqltest.Require(t, s.Cache(ctx, common.SHA256Hex([]byte("hash")), []web.Result{{Title: "t"}}, now.Add(time.Minute)))
	if h, ok, e := s.Cached(ctx, common.SHA256Hex([]byte("hash")), now); e != nil || !ok || len(h) != 1 {
		t.Fatal(h, ok, e)
	}
	if _, ok, e := s.Cached(ctx, common.SHA256Hex([]byte("hash")), now.Add(time.Minute)); e != nil || ok {
		t.Fatal(ok, e)
	}
	page := publicweb.Page{Status: "success", URL: "https://example.org/"}
	id, e := s.SavePublicPage(ctx, room.ID, page)
	sqltest.Require(t, e)
	if got, e := s.ReadPublicPage(ctx, room.ID, id); e != nil || got.URL != page.URL {
		t.Fatal(got, e)
	}
	if _, e := s.ReadPublicPage(ctx, "other", id); e == nil {
		t.Fatal("shared private page")
	}
}
