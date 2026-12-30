package publication

import (
	"context"
	data "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	"github.com/dearsprout/sprout/internal/shared/publicweb"
	"testing"
	"time"
)

func TestExpiredPageDoesNotReachReader(t *testing.T) {
	s := &Service{}
	s.SetPublicReader(func(context.Context, string) (publicweb.Page, error) {
		t.Fatal("expired evidence was read")
		return publicweb.Page{}, nil
	})
	_, bad, err := s.checkPublicPages(t.Context(), "s", []data.PublicSource{{ID: "source", ExpiresAt: time.Now().Add(-time.Minute)}})
	if err != nil || bad["source"] != "public_expired" {
		t.Fatalf("bad=%v err=%v", bad, err)
	}
}
